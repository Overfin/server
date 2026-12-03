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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/store"
)

// A playlist lists every segment, from its start to the next's, the MP4
// segments' init segment first, and ends.
func TestPlaylist(t *testing.T) {
	got := string(playlist([]float64{0, 6, 12}, 15.5, ".mp4"))
	for _, want := range []string{"#EXT-X-TARGETDURATION:6\n", "#EXT-X-MAP:URI=\"hls1/main/-1.mp4\"\n", "#EXTINF:6.000000,\nhls1/main/0.mp4\n",
		"#EXTINF:3.500000,\nhls1/main/2.mp4\n#EXT-X-ENDLIST\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// ownSetup makes a 20 s video with ffmpeg (a keyframe every 2 s) and a
// Maker on the processor; skipped without ffmpeg.
func ownSetup(t *testing.T) (*OwnMaker, Order) {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	media := t.TempDir()
	in := filepath.Join(media, "film.mkv")
	gen := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=25:duration=20",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=20", "-c:v", "libx264", "-g", "50", "-c:a", "aac", "-y", in)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	m := &OwnMaker{FFmpeg: ff, Dir: t.TempDir(),
		Path:      func(context.Context, string, string) (string, error) { return in, nil },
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
		Facts: wire.Copy{DurationMs: 20_000, Video: &wire.VideoStream{Codec: "h264", Width: 640, Height: 360},
			AudioTracks: []wire.CopyAudio{{ID: "a1", Codec: "aac", Channels: 1}}}}
	return m, Order{ItemID: "i", SourceID: "s", Copy: c, Segments: SegmentsTS, Audio: &AudioOrder{Index: 1, Copy: true}}
}

func segment(t *testing.T, m *OwnMaker, id, name string) int64 {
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
func TestOwnMakerTranscode(t *testing.T) {
	m, o := ownSetup(t)
	o.Video = &VideoOrder{Codec: "h264", MaxHeight: 240, MaxBitrate: 500_000}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 4 || made.Height != 240 || made.Width != 426 || made.VideoCodec != "h264" {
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

// A remux: a segment at each keyframe; started further on, its first
// run begins at the segment holding the start.
func TestOwnMakerRemux(t *testing.T) {
	m, o := ownSetup(t)
	o.Video = &VideoOrder{Copy: true}
	o.StartMs = 9000
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 10 || !made.VideoCopied || !made.AudioCopied {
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
func TestOwnMakerRemuxStartsAtItsKeyframe(t *testing.T) {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	m, o := ownSetup(t)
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

// A remux of a file whose keyframes weren't read yet reads them from the
// file first and keeps them; a file without any is kept as read, with
// none, and refused; a read past KeyframesWait is refused, nothing kept.
func TestOwnMakerReadsKeyframesAtStart(t *testing.T) {
	m, o := ownSetup(t)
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
	m.ReadKeyframes = func(context.Context, io.ReaderAt, int64) ([]int64, error) { return nil, errors.New("no index") }
	if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil || len(kept) != 1 || kept[0] != nil {
		t.Errorf("without keyframes: %v, kept %v", err, kept)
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
func TestOwnMakerTry(t *testing.T) {
	m, o := ownSetup(t)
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
func TestOwnMakerChecksTheFile(t *testing.T) {
	m, o := ownSetup(t)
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
	m.Path = func(context.Context, string, string) (string, error) { return list, nil }
	m.Libraries = func(context.Context) (files.Libraries, error) { return files.NewLibraries([]string{media}), nil }
	o.Copy.Fingerprint = fp
	if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil {
		t.Errorf("a playlist: %v", err)
	}
}
