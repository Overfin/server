package delivery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/subtitles"
)

// A playlist lists every segment, from its start to the next's, the MP4
// segments' init segment first, and ends.
func TestPlaylist(t *testing.T) {
	got := string(playlist([]float64{0, 6, 12}, 15.5, ".mp4"))
	for _, want := range []string{"#EXT-X-TARGETDURATION:6\n", "#EXT-X-MAP:URI=\"-1.mp4\"\n", "#EXTINF:6.000000,\n0.mp4\n",
		"#EXTINF:3.500000,\n2.mp4\n#EXT-X-ENDLIST\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// ffmpegSetup makes a 20 s video with ffmpeg (a keyframe every 2 s) and a
// Maker on the processor; skipped without ffmpeg.
func ffmpegSetup(t *testing.T) (*FFmpegMaker, Order) {
	t.Helper()
	return ffmpegSetupOf(t, "20", "20", 20_000)
}

// ffmpegSetupOf is ffmpegSetup's with its picture's and its sound's
// lengths (seconds), and the copy's.
func ffmpegSetupOf(t *testing.T, video, audio string, durationMs int64) (*FFmpegMaker, Order) {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	media := t.TempDir()
	in := filepath.Join(media, "film.mkv")
	gen := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=25:duration="+video,
		"-f", "lavfi", "-i", "sine=frequency=440:duration="+audio, "-c:v", "libx264", "-g", "50", "-c:a", "aac", "-y", in)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	m := &FFmpegMaker{FFmpeg: ff, Dir: t.TempDir(),
		Path:      func(context.Context, string, string) ([]string, error) { return []string{in}, nil },
		Libraries: func(context.Context) (files.Libraries, error) { return files.NewLibraries([]string{media}), nil },
		Hardware:  func(context.Context) Hardware { return Hardware{} },
		Keyframes: func(context.Context, string) ([]int64, bool, error) {
			return []int64{0, 2000, 4000, 6000, 8000, 10000, 12000, 14000, 16000, 18000}, true, nil
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	f, err := files.NewLibraries([]string{media}).Open(in)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := files.Fingerprint(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	c := store.IndexedCopy{ItemID: "i", SourceID: "s", Fingerprint: fp, Streams: map[string]int{"v": 0, "a1": 1},
		Facts: wire.Copy{DurationMs: durationMs, Video: &wire.VideoStream{Codec: "h264", Width: 640, Height: 360},
			AudioTracks: []wire.CopyAudio{{ID: "a1", Codec: "aac", Channels: 1}}}}
	return m, Order{ItemID: "i", SourceID: "s", Copy: c, Segments: SegmentsTS, Audio: &AudioOrder{Index: 1, Copy: true}}
}

func segment(t *testing.T, m *FFmpegMaker, id, name string) int64 {
	t.Helper()
	f, err := m.Segment(context.Background(), id, name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer f.Close()
	st, _ := f.Stat()
	return st.Size()
}

// A transcode: its playlist of 6 s segments; a segment far past what's
// made restarts ffmpeg there; stopping deletes its folder.
func TestFFmpegMakerTranscode(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Codec: "h264", MaxHeight: 240, MaxBitrate: 500_000}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 4 || made.Height != 240 || made.Width != 426 {
		t.Fatalf("made: %d segments, %+v", n, made)
	}
	if segment(t, m, made.ID, "0.ts") == 0 {
		t.Error("s0 empty")
	}
	if segment(t, m, made.ID, "3.ts") == 0 {
		t.Error("s3 empty")
	}
	if _, err := m.Segment(context.Background(), made.ID, "4.ts"); err == nil {
		t.Error("a segment past the end")
	}
	dir := filepath.Join(m.Dir, made.ID)
	m.Stop(context.Background(), made.ID)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("its folder stayed")
	}
	if _, err := m.Segment(context.Background(), made.ID, "0.ts"); err != ErrGone {
		t.Errorf("after stopping: %v", err)
	}
}

// A converted copy's segments: every 6 s, a last one shorter than
// tailFoldMs folded into the one before, whatever the length.
func TestConvertedStarts(t *testing.T) {
	for _, c := range []struct {
		ms   int64
		want []float64
	}{
		{150_023, []float64{0, 6, 12, 18, 24, 30, 36, 42, 48, 54, 60, 66, 72, 78, 84, 90, 96, 102, 108, 114, 120, 126, 132, 138, 144}}, // BBB
		{150_000, []float64{0, 6, 12, 18, 24, 30, 36, 42, 48, 54, 60, 66, 72, 78, 84, 90, 96, 102, 108, 114, 120, 126, 132, 138, 144}},
		{12_000, []float64{0, 6}},
		{12_001, []float64{0, 6}},
		{12_042, []float64{0, 6}},
		{13_999, []float64{0, 6}},
		{14_000, []float64{0, 6, 12}},
		{63_000, []float64{0, 6, 12, 18, 24, 30, 36, 42, 48, 54, 60}},
		{6_000, []float64{0}},
		{1_500, []float64{0}},
		{6_010, []float64{0}},
	} {
		if got := convertedStarts(c.ms); !slices.Equal(got, c.want) {
			t.Errorf("%d ms: %v, want %v", c.ms, got, c.want)
		}
	}
}

// Lengths just past a multiple of 6 s (the file's sound or container
// going on past its picture, or a picture a frame past the mark), exact
// multiples, and BBB's (150.023 s, its picture to 150 s): ffmpeg makes
// every segment the playlist lists, the last too, at a 25 fps picture.
func TestFFmpegMakerTranscodeEveryListedSegmentMade(t *testing.T) {
	for _, c := range []struct{ video, audio string }{
		{"12", "12"}, {"12", "12.023"}, {"12.04", "12.04"}, {"12.08", "12.08"}, {"12", "12.9"}, {"18.5", "18.5"}, {"30", "30.023"},
	} {
		t.Run(c.video+"-"+c.audio, func(t *testing.T) {
			v, _ := strconv.ParseFloat(c.video, 64)
			a, _ := strconv.ParseFloat(c.audio, 64)
			m, o := ffmpegSetupOf(t, c.video, c.audio, int64(math.Round(max(v, a)*1000)))
			o.Video = &VideoOrder{Codec: "h264", MaxHeight: 240, MaxBitrate: 500_000}
			made, err := m.Start(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer m.Stop(context.Background(), made.ID)
			n := strings.Count(string(made.Playlist), "#EXTINF")
			for i := range n {
				if segment(t, m, made.ID, strconv.Itoa(i)+".ts") == 0 {
					t.Errorf("s%d empty", i)
				}
			}
		})
	}
}

// A picture ending well before its sound, short of a segment's start
// the sound reaches: ffmpeg cuts at the picture's keyframes, so it never
// makes the playlist's last segment. Every segment it made is served once
// it ended, the last too, and the one it never made is answered at once.
func TestFFmpegMakerPictureEndsFirst(t *testing.T) {
	m, o := ffmpegSetupOf(t, "11.96", "14.5", 14_500)
	o.Video = &VideoOrder{Codec: "h264", MaxHeight: 240, MaxBitrate: 500_000}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 3 {
		t.Fatalf("made: %d segments", n)
	}
	if segment(t, m, made.ID, "0.ts") == 0 {
		t.Error("s0 empty")
	}
	start := time.Now()
	if segment(t, m, made.ID, "1.ts") == 0 {
		t.Error("s1 empty")
	}
	if _, err := m.Segment(context.Background(), made.ID, "2.ts"); err != errNoSegment {
		t.Errorf("the segment never made: %v", err)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("answered in %v", took)
	}
}

// A remux: a segment at each keyframe; started further on, its first
// run begins at the segment holding the start.
func TestFFmpegMakerRemux(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Copy: true}
	o.StartMs = 9000
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 10 || made.Height != 0 {
		t.Fatalf("made: %d segments, %+v", n, made)
	}
	if segment(t, m, made.ID, "4.ts") == 0 {
		t.Error("s4 empty")
	}
	if segment(t, m, made.ID, "9.ts") == 0 {
		t.Error("s9 empty")
	}
	// Without keyframes read, no remux.
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return nil, false, nil }
	if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil {
		t.Errorf("without keyframes: %v", err)
	}
}

// A remux run started further on begins at its segment's own keyframe,
// not the one before (ffmpeg's seek steps back a little in a file with
// B-frames): its segment starts where a run from the beginning's does.
func TestFFmpegMakerRemuxStartsAtItsKeyframe(t *testing.T) {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Copy: true}
	firstPicture := func(startMs int64) float64 {
		o.StartMs = startMs
		made, err := m.Start(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Stop(context.Background(), made.ID)
		// From the start, asked in order, as a player does: no restart.
		from := 4
		if startMs == 0 {
			from = 0
		}
		var f *os.File
		for n := from; n <= 4; n++ {
			if f != nil {
				f.Close()
			}
			if f, err = m.Segment(context.Background(), made.ID, strconv.Itoa(n)+".ts"); err != nil {
				t.Fatal(err)
			}
		}
		name := f.Name()
		f.Close()
		out, err := exec.Command(probe, "-v", "error", "-select_streams", "v", "-show_entries", "packet=pts_time",
			"-of", "csv=p=0", name).Output()
		if err != nil {
			t.Fatal(err)
		}
		first := math.Inf(1)
		for _, s := range strings.Fields(string(out)) {
			if f, err := strconv.ParseFloat(strings.TrimSuffix(s, ","), 64); err == nil {
				first = min(first, f)
			}
		}
		return first
	}
	whole, restarted := firstPicture(0), firstPicture(9000)
	// Within a frame or two (ffmpeg's guessed timestamps in the run from
	// the start), far less than the 2 s to the keyframe before.
	if math.IsInf(whole, 1) || math.Abs(restarted-whole) > 0.1 {
		t.Fatalf("segment 4 starts at %.3f in a run from the start, %.3f in a run started there", whole, restarted)
	}
}

// mp4Times are an MP4 file's tracks' timescales (init segment) or the
// base decode times of its fragments' tracks (a segment), in seconds once
// both are read: box by box, as a player reads them.
func mp4Box(b []byte, typ string, each func(body []byte)) {
	for len(b) >= 8 {
		size := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
		if size < 8 || size > len(b) {
			return
		}
		if string(b[4:8]) == typ {
			each(b[8:size])
		}
		b = b[size:]
	}
}

func be(b []byte) (v uint64) {
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v
}

// firstPicture is a segment's first video base decode time, in seconds:
// track 1's tfdt, by the timescale in init.
func firstPictureTime(t *testing.T, init, seg string) float64 {
	t.Helper()
	ib, err := os.ReadFile(init)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := os.ReadFile(seg)
	if err != nil {
		t.Fatal(err)
	}
	scale := uint64(0)
	mp4Box(ib, "moov", func(moov []byte) {
		mp4Box(moov, "trak", func(trak []byte) {
			mp4Box(trak, "mdia", func(mdia []byte) {
				mp4Box(mdia, "mdhd", func(h []byte) {
					if scale == 0 { // the first track: the picture
						if h[0] == 1 {
							scale = be(h[20:24])
						} else {
							scale = be(h[12:16])
						}
					}
				})
			})
		})
	})
	base, found := uint64(0), false
	mp4Box(sb, "moof", func(moof []byte) {
		mp4Box(moof, "traf", func(traf []byte) {
			track := uint64(0)
			mp4Box(traf, "tfhd", func(h []byte) { track = be(h[4:8]) })
			mp4Box(traf, "tfdt", func(h []byte) {
				if track == 1 && !found {
					found = true
					if h[0] == 1 {
						base = be(h[4:12])
					} else {
						base = be(h[4:8])
					}
				}
			})
		})
	})
	if scale == 0 || !found {
		t.Fatalf("no picture times in %s", seg)
	}
	return float64(base) / float64(scale)
}

// A remux in MP4 segments restarted by a seek: its segments carry the
// file's times, as the run from the start's do (the player reads the
// first run's init segment only, and placed a restarted run's segments,
// counted from zero, back at the start).
func TestFFmpegMakerRemuxMP4KeepsTimes(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Segments = SegmentsMP4
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	keep := t.TempDir()
	save := func(name string) string {
		f, err := m.Segment(context.Background(), made.ID, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer f.Close()
		data, _ := io.ReadAll(f)
		p := filepath.Join(keep, name)
		os.WriteFile(p, data, 0o600)
		return p
	}
	init := save("-1.mp4")
	if first := firstPictureTime(t, init, save("0.mp4")); first > 0.2 {
		t.Errorf("segment 0 at %.3f", first)
	}
	// Segment 7 (14 s), far past what's made: a restart there.
	if at := firstPictureTime(t, init, save("7.mp4")); math.Abs(at-14) > 0.2 {
		t.Fatalf("segment 7, restarted, at %.3f, want 14", at)
	}
}

// A remux of a file whose keyframes weren't read yet reads them from the
// file first and keeps them; a file without any is kept as read, with
// none, and refused; a read that fails, or past KeyframesWait, is refused,
// nothing kept.
func TestFFmpegMakerReadsKeyframesAtStart(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Copy: true}
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return nil, false, nil }
	var kept [][]int64
	m.SaveKeyframes = func(_ context.Context, fp string, times []int64) error {
		if fp != o.Copy.Fingerprint {
			t.Errorf("kept as %s", fp)
		}
		kept = append(kept, times)
		return nil
	}
	m.ReadKeyframes = func(_ context.Context, f io.ReaderAt, size int64) ([]int64, error) {
		if size <= 0 {
			t.Errorf("size %d", size)
		}
		return []int64{0, 2000, 4000, 6000, 8000, 10000, 12000, 14000, 16000, 18000}, nil
	}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 10 || len(kept) != 1 || len(kept[0]) != 10 {
		t.Fatalf("read at start: %d segments, kept %v", n, kept)
	}

	kept = nil
	m.ReadKeyframes = func(context.Context, io.ReaderAt, int64) ([]int64, error) { return nil, subtitles.ErrNoKeyframes }
	if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil || len(kept) != 1 || kept[0] != nil {
		t.Errorf("without keyframes: %v, kept %v", err, kept)
	}

	kept = nil
	m.ReadKeyframes = func(context.Context, io.ReaderAt, int64) ([]int64, error) { return nil, syscall.EIO }
	if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil || len(kept) != 0 {
		t.Errorf("a read failing: %v, kept %v", err, kept)
	}

	kept = nil
	saved := KeyframesWait
	KeyframesWait = 50 * time.Millisecond
	defer func() { KeyframesWait = saved }()
	release := make(chan struct{})
	defer close(release)
	m.ReadKeyframes = func(context.Context, io.ReaderAt, int64) ([]int64, error) {
		<-release // a stalled mount: the context is ignored
		return []int64{0}, nil
	}
	if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil || len(kept) != 0 {
		t.Errorf("too slow: %v, kept %v", err, kept)
	}
}

// Try converts the first seconds of a copy, as the panel's GPU test, and
// leaves nothing behind; a picture ffmpeg can't read says why.
func TestFFmpegMakerTry(t *testing.T) {
	m, o := ffmpegSetup(t)
	name, took, reason, err := m.Try(context.Background(), o.Copy, Hardware{})
	if err != nil || reason != "" || took <= 0 || name != "film" {
		t.Fatalf("try: %q %v %q %v", name, took, reason, err)
	}
	broken := o.Copy
	broken.Streams = map[string]int{"v": 7}
	if _, _, reason, err := m.Try(context.Background(), broken, Hardware{}); err != nil || reason == "" {
		t.Errorf("a stream that isn't: %q %v", reason, err)
	}
	if left, _ := os.ReadDir(m.Dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// Only the copy's very file is converted, and only as its sniffed type: a
// file changed since it was probed, or one that is really a playlist
// naming other files, is refused before ffmpeg runs.
func TestFFmpegMakerChecksTheFile(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Codec: "h264", MaxHeight: 240, MaxBitrate: 500_000}
	changed := o
	changed.Copy.Fingerprint = "1-00000000000000000000000000000000"
	if _, err := m.Start(context.Background(), changed); AsRefusal(err) == nil {
		t.Errorf("a changed file: %v", err)
	}
	media := t.TempDir()
	list := filepath.Join(media, "film.mkv")
	if err := os.WriteFile(list, []byte("#EXTM3U\n#EXTINF:10,\nhttp://127.0.0.1:9/x.ts\n#EXT-X-ENDLIST\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lf, _ := files.NewLibraries([]string{media}).Open(list)
	fp, _ := files.Fingerprint(lf)
	lf.Close()
	m.Path = func(context.Context, string, string) ([]string, error) { return []string{list}, nil }
	m.Libraries = func(context.Context) (files.Libraries, error) { return files.NewLibraries([]string{media}), nil }
	o.Copy.Fingerprint = fp
	if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil {
		t.Errorf("a playlist: %v", err)
	}
}

// fakeFFmpeg is a stand-in for ffmpeg that notes its process ID in pids
// and waits to be killed, making nothing.
func fakeFFmpeg(t *testing.T) (path, pids string) {
	t.Helper()
	dir := t.TempDir()
	path, pids = filepath.Join(dir, "ffmpeg"), filepath.Join(dir, "pids")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho $$ >> "+pids+"\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, pids
}

// alive are the processes of pids still running.
func alive(t *testing.T, pids string) []string {
	t.Helper()
	b, _ := os.ReadFile(pids)
	var live []string
	for _, p := range strings.Fields(string(b)) {
		st, err := os.ReadFile("/proc/" + p + "/stat")
		if err == nil && !strings.Contains(string(st), ") Z ") {
			live = append(live, p)
		}
	}
	return live
}

// Segments a run before left from where a restart begins aren't taken for
// the new run's: they're gone when it starts.
func TestFFmpegMakerRestartForgetsOldSegments(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, _ := fakeFFmpeg(t)
	m.FFmpeg = ff
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	d := m.runs[made.ID]
	for _, n := range []int{5, 6, 7} {
		os.WriteFile(d.segmentPath(n), []byte("old"), 0o600)
	}
	d.mu.Lock()
	err = d.run(context.Background(), 6)
	high := d.refresh()
	d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.segmentPath(5)); err != nil {
		t.Error("a segment before the restart was deleted")
	}
	for _, n := range []int{6, 7} {
		if _, err := os.Stat(d.segmentPath(n)); err == nil {
			t.Errorf("segment %d of the run before kept", n)
		}
	}
	if high >= 6 {
		t.Errorf("segments done before the run made any: up to %d", high)
	}
}

// Two segments asked far ahead at once restart ffmpeg one after the
// other: every run started is stopped with the delivery, none left.
func TestFFmpegMakerRestartsAtOnce(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, pids := fakeFFmpeg(t)
	m.FFmpeg = ff
	o.Video = &VideoOrder{Copy: true}
	for round := 0; round < 5; round++ {
		made, err := m.Start(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for _, n := range []string{"7.ts", "8.ts", "9.ts"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
				defer cancel()
				m.Segment(ctx, made.ID, n)
			}()
		}
		wg.Wait()
		m.Stop(context.Background(), made.ID)
	}
	time.Sleep(200 * time.Millisecond)
	if live := alive(t, pids); len(live) > 0 {
		for _, p := range live {
			if n, err := strconv.Atoi(p); err == nil {
				syscall.Kill(n, syscall.SIGKILL)
			}
		}
		t.Fatalf("%d ffmpeg left running after their delivery stopped", len(live))
	}
}

// A delivery started far in (a resume, an audio switch) isn't paused as
// far ahead of its player before anything is asked: the init segment is
// asked first, and waits for the run's first segment.
func TestFFmpegMakerStartFarInIsntPaused(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, pids := fakeFFmpeg(t)
	m.FFmpeg = ff
	var kf []int64
	for ms := int64(0); ms < 20000; ms += 400 {
		kf = append(kf, ms)
	}
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return kf, true, nil }
	o.Video = &VideoOrder{Copy: true}
	o.StartMs = 16000 // segment 40 of 50: past pauseAhead
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	time.Sleep(2500 * time.Millisecond) // the watchdog's ticks
	live := alive(t, pids)
	if len(live) != 1 {
		t.Fatalf("runs: %v", live)
	}
	st, err := os.ReadFile("/proc/" + live[0] + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(st), ") T ") {
		t.Fatal("the run was paused before anything was asked")
	}
}

// Copied audio in MP4 segments that ends before the picture: a run asked
// past its end starts at the last segment with audio from its start on
// (one without writes no header); the segments asked after don't restart
// it, nor read the file again. Before the end, a run starts where asked.
func TestFFmpegMakerStartsWhereAudioIs(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, pids := fakeFFmpeg(t)
	m.FFmpeg = ff
	var kf []int64
	for ms := int64(0); ms < 20000; ms += 400 {
		kf = append(kf, ms)
	}
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return kf, true, nil }
	reads := 0
	m.AudioFrom = func(_ context.Context, _ io.ReaderAt, _ int64, place int, from float64) (bool, error) {
		reads++
		if place != 1 {
			t.Errorf("audio read at place %d", place)
		}
		return from < 10, nil // audio up to 10 s: segment 24 starts at 9.6 s
	}
	o.Segments = SegmentsMP4
	o.Video = &VideoOrder{Copy: true}
	o.Audio = &AudioOrder{Index: 1, Copy: true}
	o.StartMs = 16000 // segment 40
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	d := m.runs[made.ID]
	d.mu.Lock()
	start := d.runStart
	d.mu.Unlock()
	if start != 24 {
		t.Fatalf("the run starts at segment %d, want 24", start)
	}
	before := reads
	for _, n := range []string{"40.mp4", "41.mp4"} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		m.Segment(ctx, made.ID, n)
		cancel()
	}
	if live := alive(t, pids); len(live) != 1 || reads != before {
		t.Errorf("after segments 40 and 41: runs %v, file read %d more times", live, reads-before)
	}

	o.StartMs = 4000 // segment 10, with audio
	made2, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made2.ID)
	if d := m.runs[made2.ID]; d.runStart != 10 {
		t.Errorf("with audio, the run starts at segment %d, want 10", d.runStart)
	}
}

// A request waiting for its segment when a later seek restarts the run
// past it is answered at once (superseded), not after segmentWait; one
// the run still makes keeps waiting.
func TestFFmpegMakerSupersededAnsweredAtOnce(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, _ := fakeFFmpeg(t)
	m.FFmpeg = ff
	var kf []int64
	for ms := int64(0); ms < 20000; ms += 400 {
		kf = append(kf, ms)
	}
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return kf, true, nil }
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	wait := func(name string, d time.Duration) chan error {
		out := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), d)
			defer cancel()
			f, err := m.Segment(ctx, made.ID, name)
			if f != nil {
				f.Close()
			}
			out <- err
		}()
		time.Sleep(300 * time.Millisecond)
		return out
	}
	old := wait("20.ts", 10*time.Second)
	wait("40.ts", 100*time.Millisecond) // the seek after it: a run from 40
	select {
	case err := <-old:
		if r := AsRefusal(err); r == nil || r.Why != "superseded" {
			t.Fatalf("segment 20 after the seek to 40: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("segment 20 still waiting after the seek to 40")
	}
	kept := wait("41.ts", 2*time.Second)
	wait("42.ts", 100*time.Millisecond) // made by the same run: no restart
	if err := <-kept; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("segment 41, which the run makes: %v", err)
	}
}

// A paused run whose restart fails leaves no process to resume: the next
// request is refused, not a crash.
func TestFFmpegMakerPausedRestartFails(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, _ := fakeFFmpeg(t)
	m.FFmpeg = ff
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	d := m.runs[made.ID]
	d.mu.Lock()
	d.cmd.Process.Signal(syscall.SIGSTOP)
	d.paused = true
	d.ffmpeg = filepath.Join(t.TempDir(), "none")
	d.mu.Unlock()
	if _, err := m.Segment(context.Background(), made.ID, "9.ts"); err == nil {
		t.Fatal("a restart that couldn't start served a segment")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := m.Segment(ctx, made.ID, "1.ts"); err == nil {
		t.Fatal("served without a run")
	}
}

// A remux whose first two keyframes are less than 0.1 s apart: each
// keyframe still starts its own segment, so the segments are those the
// playlist names (ffmpeg merged the first two, and every segment after
// held the playlist's next; the last was never made).
func TestFFmpegMakerRemuxCloseKeyframes(t *testing.T) {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	m, o := ffmpegSetupOf(t, "12", "12", 12_000)
	ins, _ := m.Path(context.Background(), "", "")
	in := ins[0]
	gen := exec.Command(m.FFmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25:duration=12",
		"-c:v", "libx264", "-g", "1000", "-sc_threshold", "0", "-force_key_frames", "0,0.04,2,4,6,8,10", "-y", in)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f, err := files.NewLibraries([]string{filepath.Dir(in)}).Open(in)
	if err != nil {
		t.Fatal(err)
	}
	o.Copy.Fingerprint, _ = files.Fingerprint(f)
	f.Close()
	o.Copy.Streams, o.Copy.Facts.AudioTracks, o.Audio = map[string]int{"v": 0}, nil, nil
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) {
		return []int64{0, 40, 2000, 4000, 6000, 8000, 10000}, true, nil
	}
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	length := func(name string) float64 {
		sf, err := m.Segment(context.Background(), made.ID, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer sf.Close()
		out, _ := exec.Command(probe, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", sf.Name()).Output()
		d, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		return d
	}
	if d := length("0.ts"); d > 0.5 {
		t.Errorf("0.ts: %.2f s, want the first keyframe's 0.04", d)
	}
	if d := length("1.ts"); d < 1.5 || d > 2.5 {
		t.Errorf("1.ts: %.2f s, want 1.96", d)
	}
	length("6.ts")
}

// A remux whose playlist MSFP would refuse (a segment over 60 s, too many
// segments) is refused before ffmpeg runs, as a delivery the player steps
// down from.
func TestFFmpegMakerRemuxRefusedPlaylist(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Copy: true}
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return []int64{0, 2000}, true, nil }
	o.Copy.Facts.DurationMs = 90_000
	_, err := m.Start(context.Background(), o)
	refusedWith(t, err, 409, "keyframes-too-far")
	many := make([]int64, wire.MaxPlaylistURIs)
	for i := range many {
		many[i] = int64(i) * 10
	}
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return many, true, nil }
	o.Copy.Facts.DurationMs = int64(len(many)) * 10
	_, err = m.Start(context.Background(), o)
	refusedWith(t, err, 409, "too-many-keyframes")
	if entries, _ := os.ReadDir(m.Dir); len(entries) != 0 {
		t.Errorf("made: %d folders", len(entries))
	}
}

// A segment asked by a request that took the delivery just before Stop
// did starts no ffmpeg once Stop ran: none would ever be stopped.
func TestFFmpegMakerNoRunAfterStop(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	d := m.runs[made.ID]
	m.mu.Unlock()
	if err := m.Stop(context.Background(), made.ID); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	err = d.run(context.Background(), 5)
	running := d.cmd != nil && d.cmd.ProcessState == nil
	d.mu.Unlock()
	if !errors.Is(err, ErrGone) {
		t.Errorf("run after Stop: %v", err)
	}
	if running {
		d.mu.Lock()
		d.kill()
		d.mu.Unlock()
		t.Error("an ffmpeg started after Stop")
	}
}

// A transcode whose playlist would pass MSFP's 50,000 segments (a file
// saying it lasts 100 days) is refused before its list is built or
// ffmpeg runs; it was made, then refused by the playlist's size cap after.
func TestFFmpegMakerTranscodeTooLong(t *testing.T) {
	m, o := ffmpegSetup(t)
	o.Video = &VideoOrder{Codec: "h264", MaxHeight: 360, MaxBitrate: 1_000_000}
	o.Copy.Facts.DurationMs = 100 * 24 * 3600 * 1000
	_, err := m.Start(context.Background(), o)
	refusedWith(t, err, 409, "too-long")
	if entries, _ := os.ReadDir(m.Dir); len(entries) != 0 {
		t.Errorf("made: %d folders", len(entries))
	}
}

// A seek's search for where the audio ends (many reads, each up to
// audioWait) lets go of the delivery meanwhile: its other requests (a
// Ping here), and the watchdog, aren't held for it; and a request given
// up stops searching.
func TestFFmpegMakerAudioSearchHoldsNothing(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, _ := fakeFFmpeg(t)
	m.FFmpeg = ff
	var kf []int64
	for ms := int64(0); ms < 20000; ms += 400 {
		kf = append(kf, ms)
	}
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) { return kf, true, nil }
	var mu sync.Mutex
	reads := 0
	m.AudioFrom = func(ctx context.Context, _ io.ReaderAt, _ int64, _ int, from float64) (bool, error) {
		mu.Lock()
		reads++
		mu.Unlock()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		return from < 10, nil
	}
	o.Segments = SegmentsMP4
	o.Video = &VideoOrder{Copy: true}
	o.Audio = &AudioOrder{Index: 1, Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)

	searching := make(chan struct{})
	go func() {
		defer close(searching)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m.Segment(ctx, made.ID, "45.mp4")
	}()
	time.Sleep(100 * time.Millisecond)
	began := time.Now()
	m.Ping(context.Background(), made.ID)
	if took := time.Since(began); took > 200*time.Millisecond {
		t.Errorf("a Ping waited %v for the search", took)
	}
	<-searching

	// Another delivery, a seek given up during its search: answered then.
	made2, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made2.ID)
	mu.Lock()
	before := reads
	mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	began = time.Now()
	if _, err := m.Segment(ctx, made2.ID, "45.mp4"); err == nil {
		t.Error("a segment given up was answered")
	}
	mu.Lock()
	more := reads - before
	mu.Unlock()
	if took := time.Since(began); took > time.Second || more > 2 {
		t.Errorf("given up after 400 ms, answered after %v, %d reads", took, more)
	}
}
