package delivery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/msfp-io/msfp-go/describe"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/fflog"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/subtitles"
)

// FFmpegMaker is the Maker that runs ffmpeg (part 2 of the transcoder
// plan): it writes a delivery's segments to its own folder and serves them
// from there, its playlist made beforehand, complete. A converted picture
// is cut every SegmentSeconds (a keyframe forced there); a copied one at
// each of its file's keyframes, read from the file's index beforehand
// (package copies). ffmpeg is restarted at a segment asked before its run
// or far past what it made, paused while far ahead of the player, and
// stopped after Idle without a read or a ping.
type FFmpegMaker struct {
	// FFmpeg is ffmpeg's path.
	FFmpeg string
	// Dir is the folder deliveries are written in, each in its own; its
	// content is Overfin's alone (Clear empties it).
	Dir string
	// Path is a version's files, opened only within Libraries: one,
	// or a stacked film's parts in order.
	Path      func(ctx context.Context, itemID, sourceID string) ([]string, error)
	Libraries func(ctx context.Context) (files.Libraries, error)
	// PartLength is a stacked film's part's length (ms), by its file's
	// fingerprint, as the copies keeper read it; ok false when it hasn't.
	PartLength func(ctx context.Context, fingerprint string) (ms int64, ok bool, err error)
	// Hardware is where pictures are converted now (the control panel's
	// choice).
	Hardware func(ctx context.Context) Hardware
	// Keyframes are a file's keyframes (ms), by fingerprint; ok false
	// when not read.
	Keyframes func(ctx context.Context, fingerprint string) ([]int64, bool, error)
	// ReadKeyframes reads a file's keyframes (ms, sorted) from the file
	// itself, and SaveKeyframes keeps them by fingerprint (none for a
	// file without): a remux of a file the copies keeper hasn't read yet
	// reads them first, within KeyframesWait.
	ReadKeyframes func(ctx context.Context, file io.ReaderAt, size int64) ([]int64, error)
	SaveKeyframes func(ctx context.Context, fingerprint string, times []int64) error
	// AudioFrom says whether a file's audio track at place (ffprobe's
	// stream index) has a block at or after from seconds
	// (subtitles.AudioFrom): a run copying audio into MP4 segments starts
	// where it still has some. Nil: not asked.
	AudioFrom func(ctx context.Context, file io.ReaderAt, size int64, place int, from float64) (bool, error)
	Logger    *slog.Logger

	mu    sync.Mutex
	runs  map[string]*ffmpegDelivery
	watch sync.Once
}

// KeyframesWait bounds reading a file's keyframes when a remux starts:
// past it (a slow mount), the remux is refused as without keyframes, and
// the player steps down to a transcode.
var KeyframesWait = 5 * time.Second

// Idle is how long a delivery lives without a segment read or a ping.
const Idle = 2 * time.Minute

// The pause: ffmpeg is paused once this many segments past the last one
// asked, and resumed under resumeAhead.
const (
	pauseAhead  = 30
	resumeAhead = 15
	// farAhead is how far past what's made a segment asked restarts
	// ffmpeg there, rather than waiting for it.
	farAhead = 4
	// segmentWait bounds the wait for one segment.
	segmentWait = 60 * time.Second
	// audioWait bounds one AudioFrom read: past it, the audio is taken
	// to go on.
	audioWait = 5 * time.Second
	// killWait bounds the wait for a stopped run to end (a read stuck on
	// a stalled mount): past it, the delivery goes on without it; the
	// kill takes it as soon as the read returns.
	killWait = 10 * time.Second
)

// ffmpegDelivery is one delivery: its job (the run's template), its
// segments' starts (s), and the run making them now.
type ffmpegDelivery struct {
	// stopped: Stop ran, nothing runs again (a segment asked meanwhile,
	// which took the delivery before Stop did, would start an ffmpeg no
	// one stops).
	stopped bool
	id      string
	dir     string
	ext     string
	ffmpeg  string
	// file is the copy's file (or files), open for the delivery's life:
	// each run's input.
	file   *input
	hw     Hardware
	tmpl   job
	starts []float64
	end    float64 // the copy's duration (s)
	copied bool
	logger *slog.Logger
	// audioFrom, for audio copied into MP4 segments, says whether it goes
	// on at or after a time (nil: not asked). audible and silent bound
	// where it ends, as segments: a run from audible or before has audio,
	// none from silent on. d.mu guards them.
	audioFrom       func(ctx context.Context, from float64) bool
	audible, silent int

	mu     sync.Mutex
	cmd    *exec.Cmd
	exited chan struct{}
	runErr *error // the run's end, once exited is closed
	// ours is set when Overfin stops the run (kill): its end isn't a
	// failure to log.
	ours     *atomic.Bool
	runStart int
	done     map[int]bool // segments complete on disk
	paused   bool
	lastRead time.Time
	asked    int
	// gen counts the runs: a request waiting for its segment sees another
	// request's restart by it.
	gen int
	// dying is the exit of the run last stopped, nil once it ended: no run
	// starts before, as it would write into the same folder. switching
	// counts the requests waiting for it to start their run, the lock let
	// go: no run then isn't a failed one.
	dying     <-chan struct{}
	switching int
}

// Encoders are what ffmpeg makes on the hardware chosen now.
func (m *FFmpegMaker) Encoders(ctx context.Context) (Encoders, error) {
	hw := m.Hardware(ctx)
	e := Encoders{Video: []string{"h264", "hevc", "av1"}, ToneMapping: true, Hardware: hw.API != ""}
	if hw.API != "" {
		e.Video = hw.Encodes
	}
	e.Audio = []string{"aac", "ac3", "eac3", "mp3", "opus", "flac"}
	return e, nil
}

// Start makes an order: its segments' playlist, and ffmpeg running from
// the segment that holds its start.
func (m *FFmpegMaker) Start(ctx context.Context, o Order) (*Made, error) {
	c := o.Copy
	if o.Video == nil && o.Audio == nil {
		return nil, refused("nothing-asked")
	}
	if c.Facts.DurationMs <= 0 {
		return nil, refused("no-duration")
	}
	copied := o.Video != nil && o.Video.Copy
	j, file, err := m.jobOf(ctx, o)
	if err != nil {
		return nil, err
	}
	var starts []float64
	// offset is a Matroska file's first keyframe time, when its times
	// don't start at 0 (cut from a broadcast, say): its index's times are
	// the file's own, while the player's and ffmpeg's -ss count from the
	// file's start. Taken off, a restart at the keyframe of 14 s in a file
	// starting at 10 s no longer began at 22 s.
	var offset int64
	if copied {
		kf, err := m.keyframesOf(ctx, c.Fingerprint, file.File)
		if err != nil {
			file.Close()
			return nil, err
		}
		if j.Demuxer == "matroska" && len(kf) > 0 && kf[0] > 0 {
			offset = kf[0]
			j.Offset = float64(offset) / 1000
		}
		for _, k := range kf {
			if k-offset < c.Facts.DurationMs {
				starts = append(starts, float64(k-offset)/1000)
			}
		}
		if len(starts) == 0 {
			file.Close()
			return nil, refused("no-keyframes")
		}
		// Its playlist must be one MSFP takes (a segment of 60 s at most,
		// 50,000 at most): refused before ffmpeg runs, the player steps
		// down to a transcode, whose segments are SegmentSeconds.
		if why := segmentsRefused(starts, float64(c.Facts.DurationMs)/1000); why != "" {
			file.Close()
			return nil, refused(why)
		}
	} else {
		// A transcode's playlist too (50,000 segments at most: 83 hours),
		// checked before it's built: a file saying it lasts 100 days made
		// a list of 1.4 million, sent to ffmpeg and refused only after.
		if n := (c.Facts.DurationMs + SegmentSeconds*1000 - 1) / (SegmentSeconds * 1000); n+1 > wire.MaxPlaylistURIs {
			file.Close()
			return nil, refused("too-long")
		}
		starts = convertedStarts(c.Facts.DurationMs)
	}
	hw := m.Hardware(ctx)
	if _, err := ffmpegArgs(j, hw); err != nil {
		file.Close()
		return nil, refused("not-made")
	}
	id := newDeliveryID()
	dir := filepath.Join(m.Dir, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		file.Close()
		return nil, err
	}
	j.Dir = dir
	ext := ".ts"
	if o.Segments == SegmentsMP4 {
		ext = ".mp4"
	}
	d := &ffmpegDelivery{id: id, dir: dir, ext: ext, ffmpeg: m.FFmpeg, file: file, hw: hw, tmpl: j, starts: starts, end: float64(c.Facts.DurationMs) / 1000, copied: copied,
		logger: m.Logger, done: map[int]bool{}, lastRead: time.Now()}
	if a := o.Audio; a != nil && a.Copy && o.Segments == SegmentsMP4 && m.AudioFrom != nil {
		d.audible, d.silent = 0, len(starts)
		d.audioFrom = func(ctx context.Context, from float64) bool {
			ctx, cancel := context.WithTimeout(ctx, audioWait)
			defer cancel()
			ok, err := m.AudioFrom(ctx, file, file.Info.Size(), a.Index, from+float64(offset)/1000) // the file's own times
			return ok || err != nil
		}
	}
	first := 0
	for i, s := range starts {
		if s*1000 <= float64(o.StartMs) {
			first = i
		}
	}
	// The player asks from there: until it does (the init segment comes
	// first), the run isn't taken as far ahead of it and paused.
	d.asked = first
	d.mu.Lock()
	from, err := d.startFor(ctx, first)
	if err == nil {
		if err = d.run(ctx, from); err != nil {
			err = busy("maker-failed")
		}
	}
	d.mu.Unlock()
	if err != nil {
		file.Close()
		os.RemoveAll(dir)
		return nil, err
	}
	m.mu.Lock()
	if m.runs == nil {
		m.runs = map[string]*ffmpegDelivery{}
	}
	m.runs[id] = d
	m.mu.Unlock()
	m.watch.Do(func() { go m.watchdog() })

	made := &Made{ID: id, Playlist: playlist(starts, float64(c.Facts.DurationMs)/1000, ext)}
	if v := o.Video; v != nil && !v.Copy {
		made.Height = outHeight(v, c.Facts.Video)
		made.Width = outWidth(c.Facts.Video, made.Height)
		made.VideoBitrate = v.MaxBitrate
	}
	return made, nil
}

// jobOf is an order's job, its folder not set, and the copy's file,
// opened through the libraries' checks (rule 78), checked to be the
// copy's (its fingerprint), its type sniffed from its first bytes as the
// probe does; the caller closes it. The file is ffmpeg's input, as its
// descriptor 3, at every run.
// keyframesOf are the keyframes of the copy's file (open, its fingerprint
// checked): those kept, else read from the file now and kept, within
// KeyframesWait. None: a refusal (no-keyframes).
func (m *FFmpegMaker) keyframesOf(ctx context.Context, fingerprint string, file *files.File) ([]int64, error) {
	kf, ok, err := m.Keyframes(ctx, fingerprint)
	if err != nil {
		return nil, err
	}
	if !ok && m.ReadKeyframes != nil && m.SaveKeyframes != nil {
		type read struct {
			times []int64
			err   error
		}
		// A read on a stalled mount ignores the context: it's left to
		// end on its own (the file closed under it with the refusal).
		done := make(chan read, 1)
		readCtx, cancel := context.WithTimeout(ctx, KeyframesWait)
		defer cancel()
		go func() {
			times, err := m.ReadKeyframes(readCtx, file, file.Info.Size())
			done <- read{times, err}
		}()
		select {
		case r := <-done:
			if readCtx.Err() != nil {
				break // out of time: not kept, the keeper reads it later
			}
			if r.err != nil && !errors.Is(r.err, subtitles.ErrNoKeyframes) {
				break // the file couldn't be read now: not kept, read again later
			}
			if r.err != nil {
				r.times = nil // kept as read, with none
			}
			if err := m.SaveKeyframes(ctx, fingerprint, r.times); err != nil {
				m.Logger.Warn("keeping a file's keyframes failed", "err", err)
			}
			kf = r.times
		case <-readCtx.Done():
			m.Logger.Info("a file's keyframes took too long to read", "wait", KeyframesWait)
		}
	}
	if len(kf) == 0 {
		return nil, refused("no-keyframes")
	}
	return kf, nil
}

func (m *FFmpegMaker) jobOf(ctx context.Context, o Order) (job, *input, error) {
	c := o.Copy
	paths, err := m.Path(ctx, c.ItemID, c.SourceID)
	if err != nil || len(paths) == 0 {
		return job{}, nil, unreachable("no-file")
	}
	libs, err := m.Libraries(ctx)
	if err != nil {
		return job{}, nil, err
	}
	first, err := libs.Open(paths[0])
	if err != nil {
		return job{}, nil, unreachable("no-file")
	}
	f := &input{File: first}
	if fp, err := files.Fingerprint(first); err != nil || fp != c.Fingerprint {
		f.Close()
		return job{}, nil, unreachable("no-file")
	}
	head := make([]byte, describe.SniffSize)
	n, _ := first.ReadAt(head, 0)
	demuxer := describe.Demuxer(describe.Sniff(head[:n]))
	if demuxer == "" {
		f.Close()
		return job{}, nil, refused("not-made")
	}
	if len(paths) > 1 {
		// A stacked film: its parts read as one (input), converted only
		// (Executor.Plan): copied, each part's keyframes and times are
		// its own.
		if o.Video != nil && o.Video.Copy || o.Audio != nil && o.Audio.Copy || startsWithID3(head[:n]) || m.PartLength == nil {
			f.Close()
			return job{}, nil, refused("not-made")
		}
		var lengths []int64
		length := func(fp string) error {
			ms, ok, err := m.PartLength(ctx, fp)
			switch {
			case err != nil:
				return err
			case !ok || ms <= 0:
				return refused("not-read") // the copies keeper reads it first
			}
			lengths = append(lengths, ms)
			return nil
		}
		if err := length(c.Fingerprint); err != nil {
			f.Close()
			return job{}, nil, err
		}
		for _, p := range paths[1:] {
			part, err := libs.Open(p)
			if err != nil {
				f.Close()
				return job{}, nil, unreachable("no-file")
			}
			f.more = append(f.more, part)
			n, _ := part.ReadAt(head, 0)
			if describe.Demuxer(describe.Sniff(head[:n])) != demuxer || startsWithID3(head[:n]) {
				f.Close()
				return job{}, nil, refused("not-made")
			}
			fp, err := files.Fingerprint(part)
			if err == nil {
				err = length(fp)
			}
			if err != nil {
				f.Close()
				return job{}, nil, err
			}
		}
		if f.list, err = concatList(lengths); err != nil {
			f.Close()
			return job{}, nil, err
		}
	}
	j := job{Demuxer: demuxer, Parts: len(paths), Order: o, Video: c.Facts.Video}
	if o.Video != nil {
		v, ok := c.Streams["v"]
		if !ok {
			f.Close()
			return job{}, nil, refused("no-video-stream")
		}
		j.VideoIndex = v
	}
	if o.Audio != nil {
		for _, t := range c.Facts.AudioTracks {
			if i, ok := c.Streams[t.ID]; ok && i == o.Audio.Index {
				j.AudioChannels = t.Channels
			}
		}
	}
	return j, f, nil
}

// TestSeconds is how much of a video Try converts.
const TestSeconds = 10

// Try converts the first seconds of a copy's picture to H.264 (1080p at
// most, tone mapped) on hw, in a folder of its own removed after, as the
// control panel's GPU test: its file's name (without its folder or
// extension), how long it took, or why it failed (ffmpeg's error lines).
func (m *FFmpegMaker) Try(ctx context.Context, c store.IndexedCopy, hw Hardware) (name string, took time.Duration, reason string, err error) {
	o := Order{Copy: c, Segments: SegmentsTS,
		Video: &VideoOrder{Codec: "h264", MaxHeight: 1080, MaxBitrate: 8_000_000, ToneMap: true}}
	j, file, err := m.jobOf(ctx, o)
	if err != nil {
		return "", 0, "", err
	}
	defer file.Close()
	name = strings.TrimSuffix(filepath.Base(file.Real), filepath.Ext(file.Real))
	j.Dir = filepath.Join(m.Dir, "test-"+newDeliveryID())
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return "", 0, "", err
	}
	defer os.RemoveAll(j.Dir)
	args, err := ffmpegArgs(j, hw)
	if err != nil {
		return name, 0, "Overfin doesn't convert this video on this GPU.", nil
	}
	out := args[len(args)-2:]
	args = append(append(args[:len(args)-2:len(args)-2], "-t", strconv.Itoa(TestSeconds)), out...)
	cmd := exec.CommandContext(ctx, m.FFmpeg, args...)
	cmd.Dir = j.Dir
	cmd.ExtraFiles = file.descriptors()
	var log strings.Builder
	cmd.Stderr = &limitedWriter{w: &log, left: 64 << 10}
	start := time.Now()
	if err := cmd.Run(); err != nil {
		return name, 0, errorLines(log.String()), nil
	}
	return name, time.Since(start), "", nil
}

// limitedWriter keeps the first bytes written to it, then drops the rest.
type limitedWriter struct {
	w    *strings.Builder
	left int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.left > 0 {
		n := min(len(p), l.left)
		l.w.Write(p[:n])
		l.left -= n
	}
	return len(p), nil
}

// errorLines are the first three lines of an ffmpeg log that say what
// went wrong, without ffmpeg's "[name @ 0x…]" before them.
func errorLines(text string) string {
	var reasons []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(ffmpegPrefix.ReplaceAllString(line, ""))
		if line != "" && !slices.Contains(reasons, line) && len(line) < 300 {
			reasons = append(reasons, line)
		}
		if len(reasons) == 3 {
			break
		}
	}
	if len(reasons) == 0 {
		return "ffmpeg failed without saying why."
	}
	return strings.Join(reasons, " · ")
}

// ffmpegPrefix is ffmpeg's "[name @ 0x1234]" before a message.
var ffmpegPrefix = regexp.MustCompile(`\[[^\]]* @ 0x[0-9a-f]+\]\s*`)

func newDeliveryID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// tailFoldMs is the longest end of a converted copy past its last
// SegmentSeconds mark listed in the segment before rather than as one of
// its own. ffmpeg cuts at a picture's keyframe only: it writes a segment
// from a mark only if a picture starts at it or after, and a file whose
// sound or container goes on a little past its last picture (BBB: picture
// to 150.000 s, file 150.023 s; sound 1 s past it in some) has none there.
// Listed, that segment never came (a 404): the app's download of it
// failed every time. Folded, at most this much of the end's picture,
// where ffmpeg did write it, is left out.
const tailFoldMs = 2000

// convertedStarts are a converted copy's segment starts: every
// SegmentSeconds from 0, a last one less than tailFoldMs before the end
// folded into the one before (the first kept).
func convertedStarts(durationMs int64) []float64 {
	var starts []float64
	for t := int64(0); t < durationMs; t += SegmentSeconds * 1000 {
		if t > 0 && durationMs-t < tailFoldMs {
			break
		}
		starts = append(starts, float64(t)/1000)
	}
	return starts
}

// segmentsRefused says why a remux's segments, cut at its keyframes,
// make a playlist MSFP refuses (wire.FilterPlaylist): one longer than its
// target duration's limit, or too many; "" when none.
func segmentsRefused(starts []float64, end float64) string {
	if len(starts)+1 > wire.MaxPlaylistURIs { // and the init segment
		return "too-many-keyframes"
	}
	for i, s := range starts {
		next := end
		if i+1 < len(starts) {
			next = starts[i+1]
		}
		if int(next-s+0.999) > wire.MaxTargetDuration {
			return "keyframes-too-far"
		}
	}
	return ""
}

// playlist is a delivery's media playlist, complete: each segment from
// its start to the next's (the last to the end), its MP4 segments' init
// segment first, named as Segment takes them (<n><ext>, the init segment
// -1.mp4).
func playlist(starts []float64, end float64, ext string) []byte {
	var body strings.Builder
	longest := 0.0
	for i, s := range starts {
		next := end
		if i+1 < len(starts) {
			next = starts[i+1]
		}
		d := max(next-s, 0.001)
		longest = max(longest, d)
		fmt.Fprintf(&body, "#EXTINF:%.6f,\n%d%s\n", d, i, ext)
	}
	var b strings.Builder
	version := 3
	if ext == ".mp4" {
		version = 7
	}
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:%d\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n",
		version, int(longest+0.999))
	if ext == ".mp4" {
		b.WriteString("#EXT-X-MAP:URI=\"-1.mp4\"\n")
	}
	b.WriteString(body.String())
	b.WriteString("#EXT-X-ENDLIST\n")
	return []byte(b.String())
}

// startFor is the segment a run asked to start at n starts at: n, unless
// the copied audio ends before n starts (silent end credits). A run
// without any audio writes no MP4 header and empty segments (AC-3 and
// E-AC-3 take theirs from a packet): it starts at the last segment with
// audio from its start on, and makes the segments up to n again. Found by
// halves, kept for the delivery's next runs. d.mu is held, and let go
// during each read: a search of many reads, each up to audioWait, held
// the delivery's other requests, and the watchdog with every delivery's
// pauses and stops, all along. Another search at once only narrows the
// same bounds.
func (d *ffmpegDelivery) startFor(ctx context.Context, n int) (int, error) {
	if d.audioFrom == nil || n <= d.audible {
		return n, nil
	}
	probe := func(i int) (bool, error) {
		at := d.starts[i]
		d.mu.Unlock()
		ok := d.audioFrom(ctx, at)
		d.mu.Lock()
		if d.stopped {
			return false, ErrGone
		}
		return ok, ctx.Err()
	}
	if n < d.silent {
		ok, err := probe(n)
		if err != nil {
			return 0, err
		}
		if ok {
			d.audible = max(d.audible, n)
			return n, nil
		}
		d.silent = min(d.silent, n)
	}
	for d.silent-d.audible > 1 {
		mid := (d.audible + d.silent) / 2
		ok, err := probe(mid)
		if err != nil {
			return 0, err
		}
		if ok {
			d.audible = max(d.audible, mid)
		} else {
			d.silent = min(d.silent, mid)
		}
	}
	return d.audible, nil
}

// run starts ffmpeg at segment n, the run before stopped and ended
// (killWait at most, else busy). d.mu is held, and let go while the run
// before ends: another request may start a run meanwhile, which is
// stopped in turn (the latest asked wins; the other's request sees the
// new run).
func (d *ffmpegDelivery) run(ctx context.Context, n int) error {
	for tries := 0; ; tries++ {
		if d.stopped {
			return ErrGone
		}
		if d.cmd == nil && d.dying == nil {
			break
		}
		if tries == 3 {
			return errors.New("delivery: runs started over one another")
		}
		d.kill()
		d.switching++
		err := d.waitDead(ctx)
		d.switching--
		if err != nil {
			return err
		}
	}
	j := d.tmpl
	j.StartSegment = n
	if n > 0 {
		j.StartSeconds = d.starts[n]
		if d.copied {
			// Halfway to the next keyframe: ffmpeg's seek in a file with
			// B-frames steps back a little (about 0.13 s in Matroska), and
			// just past the keyframe it landed on the one before. It
			// starts at the keyframe before the time asked: this one.
			next := d.end
			if n+1 < len(d.starts) {
				next = d.starts[n+1]
			}
			j.SeekSeconds = (d.starts[n] + next) / 2
		}
	}
	args, err := ffmpegArgs(j, d.hw)
	if err != nil {
		return err
	}
	// The segments from n on are made again: files a run before left
	// there would be taken for this one's.
	if entries, err := os.ReadDir(d.dir); err == nil {
		for _, e := range entries {
			num, ok := strings.CutPrefix(strings.TrimSuffix(e.Name(), d.ext), "s")
			if k, err := strconv.Atoi(num); ok && err == nil && k >= n && strings.HasSuffix(e.Name(), d.ext) {
				os.Remove(filepath.Join(d.dir, e.Name()))
			}
		}
	}
	cmd := exec.Command(d.ffmpeg, args...)
	cmd.Dir = d.dir
	cmd.ExtraFiles = d.file.descriptors()
	stderr := &fflog.Tail{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		if d.logger != nil {
			d.logger.Warn("delivery: ffmpeg didn't start", "delivery", d.id, "run", d.tmpl.Order.kind(), "err", err)
		}
		return err
	}
	exited := make(chan struct{})
	var runErr error
	ours := new(atomic.Bool)
	d.cmd, d.exited, d.runErr, d.ours, d.runStart, d.paused = cmd, exited, &runErr, ours, n, false
	d.gen++
	// The run writes its segments again from n: those are no longer
	// complete.
	for k := range d.done {
		if k >= n {
			delete(d.done, k)
		}
	}
	logger, id, hw := d.logger, d.id, d.hw
	go func() {
		runErr = cmd.Wait()
		// Stopped by Overfin (a seek, another request's run, the
		// player gone, the delivery stopped): not a failure.
		if runErr != nil && !ours.Load() {
			logRunFailed(logger, id, j, hw, runErr, stderr)
		}
		close(exited)
	}()
	return nil
}

// logRunFailed logs a run that ended with an error of its own: how it
// ended and the end of what ffmpeg said, redacted (rule 54). The
// segments it didn't make are refused busy (maker-failed).
func logRunFailed(logger *slog.Logger, id string, j job, hw Hardware, err error, stderr *fflog.Tail) {
	if logger == nil {
		return
	}
	on := hw.API
	if on == "" || j.Order.Video == nil || j.Order.Video.Copy {
		on = "processor"
	}
	logger.Warn("delivery: ffmpeg failed", "delivery", id, "run", j.Order.kind(), "video", j.Order.videoEncoder(hw),
		"audio", j.Order.audioEncoder(), "on", on, "from_segment", j.StartSegment, "exit", fflog.Status(err),
		"ffmpeg", stderr.String())
}

// kind is what a run of o makes, for the log: "remux" (the picture
// copied), "transcode" (converted), or "audio" (no picture).
func (o Order) kind() string {
	switch {
	case o.Video == nil:
		return "audio"
	case o.Video.Copy:
		return "remux"
	}
	return "transcode"
}

// videoEncoder is the encoder a run of o converts its picture with on
// hw, "copy", or "" (none).
func (o Order) videoEncoder(hw Hardware) string {
	switch v := o.Video; {
	case v == nil:
		return ""
	case v.Copy:
		return "copy"
	case hw.API == CUDA:
		return v.Codec + "_nvenc"
	case hw.API == VAAPI:
		return v.Codec + "_vaapi"
	}
	return softwareVideoEncoders[o.Video.Codec]
}

// audioEncoder is the encoder a run of o converts its audio with,
// "copy", or "" (none).
func (o Order) audioEncoder() string {
	switch a := o.Audio; {
	case a == nil:
		return ""
	case a.Copy:
		return "copy"
	}
	return audioEncoders[o.Audio.Codec]
}

// kill stops the run, if any, without waiting: dying is its end. d.mu is
// held.
func (d *ffmpegDelivery) kill() {
	if d.cmd == nil {
		return
	}
	cmd := d.cmd
	d.ours.Store(true)
	d.cmd, d.dying = nil, d.exited
	if d.paused {
		cmd.Process.Signal(syscall.SIGCONT)
		d.paused = false
	}
	cmd.Process.Kill()
}

// waitDead waits for the run last stopped to end, killWait at most (a
// read stuck on a stalled mount ends it later), d.mu let go meanwhile.
// d.mu is held.
func (d *ffmpegDelivery) waitDead(ctx context.Context) error {
	dying := d.dying
	if dying == nil {
		return nil
	}
	d.mu.Unlock()
	var err error
	select {
	case <-dying:
	case <-ctx.Done():
		err = ctx.Err()
	case <-time.After(killWait):
		d.logger.Warn("delivery: a stopped ffmpeg hasn't ended yet (a stalled read?)", "delivery", d.id)
		err = errors.New("delivery: the run before hasn't ended")
	}
	d.mu.Lock()
	if err == nil && d.dying == dying {
		d.dying = nil
	}
	return err
}

// segmentPath is segment n's file.
func (d *ffmpegDelivery) segmentPath(n int) string {
	return filepath.Join(d.dir, "s"+strconv.Itoa(n)+d.ext)
}

// refresh notes which segments of the run are complete: each one whose
// next was begun, and, once the run ended well, every one it made. Its
// last may come before the playlist's: ffmpeg cuts at the picture's
// keyframes, and a picture ending before the file does (its sound going
// on) has none to start the segments after it. d.mu is held.
func (d *ffmpegDelivery) refresh() int {
	high := d.runStart - 1
	ended := d.cmd != nil && d.exitedWell()
	for n := d.runStart; n < len(d.starts); n++ {
		if d.done[n] {
			high = n
			continue
		}
		next := d.segmentPath(n + 1)
		if ended {
			next = d.segmentPath(n)
		}
		if _, err := os.Stat(next); err == nil {
			d.done[n] = true
			high = n
			continue
		}
		break
	}
	return high
}

// unmade says whether segment n will never be made: the run that would
// make it ended well without it. d.mu is held.
func (d *ffmpegDelivery) unmade(n int) bool {
	return n >= d.runStart && !d.done[n] && d.cmd != nil && d.exitedWell()
}

// exitedWell says whether the run ended, without an error. d.mu is held.
func (d *ffmpegDelivery) exitedWell() bool {
	select {
	case <-d.exited:
		return *d.runErr == nil
	default:
		return false
	}
}

// failed says whether the run ended with an error, or none runs nor is
// about to. d.mu is held.
func (d *ffmpegDelivery) failed() bool {
	if d.cmd == nil {
		return d.switching == 0
	}
	select {
	case <-d.exited:
		return *d.runErr != nil
	default:
		return false
	}
}

// errNoSegment is a segment a delivery doesn't have.
var errNoSegment = errors.New("delivery: no such segment")

// Segment opens one of a delivery's segments (<n>.ts or .mp4, or the init
// segment -1.mp4), once complete: a segment before the run or far past
// what it made restarts ffmpeg there.
func (m *FFmpegMaker) Segment(ctx context.Context, id, name string) (*os.File, error) {
	m.mu.Lock()
	d := m.runs[id]
	m.mu.Unlock()
	if d == nil {
		return nil, ErrGone
	}
	n := -1
	if name != "-1.mp4" || d.ext != ".mp4" {
		num := strings.TrimSuffix(name, d.ext)
		v, err := strconv.Atoi(num)
		if err != nil || !strings.HasSuffix(name, d.ext) || v < 0 || v >= len(d.starts) || strconv.Itoa(v) != num {
			return nil, errNoSegment
		}
		n = v
	}
	deadline := time.Now().Add(segmentWait)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return nil, ErrGone
	}
	d.lastRead = time.Now()
	if n >= 0 {
		d.asked = n
		high := d.refresh()
		// No run, and none about to (a restart whose request went away
		// while the run before ended, or whose ffmpeg didn't start): one
		// starts here, as for a segment out of the run's reach.
		noRun := func() bool { return d.cmd == nil && d.switching == 0 }
		if !d.done[n] && (n < d.runStart || n > high+farAhead || noRun()) {
			from, err := d.startFor(ctx, n)
			if err != nil {
				return nil, err
			}
			// Read again: the lock was let go meanwhile.
			high = d.refresh()
			// Unless the run makes the segment it would start at soon,
			// and goes on to n (another request may have started it).
			if !d.done[n] && (from < d.runStart || from > high+farAhead || noRun()) {
				if err := d.run(ctx, from); errors.Is(err, ErrGone) || ctx.Err() != nil && errors.Is(err, ctx.Err()) {
					return nil, err
				} else if err != nil {
					return nil, busy("maker-failed")
				}
			}
		}
	}
	if d.paused && d.cmd != nil {
		d.cmd.Process.Signal(syscall.SIGCONT)
		d.paused = false
	}
	gen := d.gen
	for {
		if n < 0 {
			// The init segment, once the run's first segment is begun.
			if _, err := os.Stat(d.segmentPath(d.runStart)); err == nil {
				return os.Open(filepath.Join(d.dir, "init.mp4"))
			}
		} else {
			high := d.refresh()
			if d.done[n] {
				return os.Open(d.segmentPath(n))
			}
			if d.unmade(n) {
				return nil, errNoSegment
			}
			// Another request restarted the run where this segment isn't
			// made (a seek after this one, the player gone past it): it's
			// answered now, not once segmentWait is over.
			if d.gen != gen && (n < d.runStart || n > high+farAhead) {
				return nil, busy("superseded")
			}
		}
		if d.failed() {
			return nil, busy("maker-failed")
		}
		if time.Now().After(deadline) {
			return nil, busy("segment-late")
		}
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			d.mu.Lock()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		d.mu.Lock()
		if d.stopped {
			return nil, ErrGone
		}
	}
}

// watchdog pauses runs far ahead of their players, and stops deliveries
// idle for Idle.
func (m *FFmpegMaker) watchdog() {
	for {
		time.Sleep(time.Second)
		m.mu.Lock()
		var all []*ffmpegDelivery
		for _, d := range m.runs {
			all = append(all, d)
		}
		m.mu.Unlock()
		for _, d := range all {
			d.mu.Lock()
			idle := time.Since(d.lastRead) > Idle
			if !idle && d.cmd != nil {
				high := d.refresh()
				switch {
				case !d.paused && high-d.asked > pauseAhead:
					d.cmd.Process.Signal(syscall.SIGSTOP)
					d.paused = true
				case d.paused && high-d.asked < resumeAhead:
					d.cmd.Process.Signal(syscall.SIGCONT)
					d.paused = false
				}
			}
			d.mu.Unlock()
			if idle {
				m.Stop(context.Background(), d.id)
			}
		}
	}
}

// Ping keeps a delivery alive.
func (m *FFmpegMaker) Ping(_ context.Context, id string) error {
	m.mu.Lock()
	d := m.runs[id]
	m.mu.Unlock()
	if d == nil {
		return ErrGone
	}
	d.mu.Lock()
	d.lastRead = time.Now()
	d.mu.Unlock()
	return nil
}

// Stop ends a delivery and deletes its segments.
func (m *FFmpegMaker) Stop(_ context.Context, id string) error {
	m.mu.Lock()
	d := m.runs[id]
	delete(m.runs, id)
	m.mu.Unlock()
	if d == nil {
		return nil
	}
	d.mu.Lock()
	d.stopped = true
	d.kill()
	// Its end waited for without the lock (the requests waiting see it
	// stopped), so the folder goes once nothing writes into it.
	d.waitDead(context.Background())
	d.mu.Unlock()
	d.file.Close()
	return os.RemoveAll(d.dir)
}

// Clear ends every delivery, and deletes what a run before left.
func (m *FFmpegMaker) Clear(ctx context.Context) error {
	m.mu.Lock()
	var ids []string
	for id := range m.runs {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(ctx, id)
	}
	entries, err := os.ReadDir(m.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && (len(e.Name()) == 32 || strings.HasPrefix(e.Name(), "test-")) {
			os.RemoveAll(filepath.Join(m.Dir, e.Name()))
		}
	}
	return nil
}

// SegmentServer is a Maker that serves its deliveries' segments itself,
// from its own folder (FFmpegMaker), rather than through the proxy.
type SegmentServer interface {
	Segment(ctx context.Context, id, name string) (*os.File, error)
}

// Segment opens one of a delivery's segments from its Maker; served is
// false when the Maker doesn't serve them itself.
func (e *Executor) Segment(ctx context.Context, s *Started, name string) (f *os.File, served bool, err error) {
	ss, ok := e.Maker.(SegmentServer)
	if !ok || s == nil || s.ID == "" {
		return nil, false, nil
	}
	f, err = ss.Segment(ctx, s.ID, name)
	return f, true, err
}
