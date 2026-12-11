package delivery

import (
	"context"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/overfin/server/internal/files"
)

// A Matroska file whose times start at 10 s (cut from a broadcast): its
// index's keyframe times are the file's own, while ffmpeg's -ss and the
// player count from its start. A restart at a keyframe began 10 s too far
// on (the keyframe of 14 s gave a picture of 24 s), and the playlist left
// out the film's last 10 s.
func TestFFmpegMakerRemuxStartOffset(t *testing.T) {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	m, o := offsetSetup(t)
	ctx := context.Background()
	o.Video = &VideoOrder{Copy: true}

	firstOf := func(name, stream string) float64 {
		out, err := exec.Command(probe, "-v", "error", "-select_streams", stream, "-show_entries", "packet=pts_time",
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
	var sound float64
	firstPicture := func(startMs int64, seg int) (float64, int) {
		o.StartMs = startMs
		made, err := m.Start(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Stop(ctx, made.ID)
		segments := strings.Count(string(made.Playlist), "#EXTINF")
		from := seg
		if startMs == 0 {
			from = 0
		}
		var f *os.File
		for n := from; n <= seg; n++ {
			if f != nil {
				f.Close()
			}
			if f, err = m.Segment(ctx, made.ID, strconv.Itoa(n)+".ts"); err != nil {
				t.Fatal(err)
			}
		}
		name := f.Name()
		f.Close()
		sound = firstOf(name, "a")
		first := firstOf(name, "v")
		return first, segments
	}
	whole, segments := firstPicture(0, 4)
	restarted, _ := firstPicture(9000, 4) // 9 s into the film: segment 4, from 8 s
	// Its sound from the picture's start, not the keyframe before's: what
	// came before is dropped, by the file's own times.
	if sound < restarted-0.05 {
		t.Errorf("the restarted run's sound starts at %.3f, its picture at %.3f", sound, restarted)
	}
	if segments != 10 {
		t.Errorf("%d segments, not 10 (20 s)", segments)
	}
	if math.IsInf(whole, 1) || math.Abs(restarted-whole) > 0.1 {
		t.Fatalf("segment 4 starts at %.3f in a run from the start, %.3f in a run started there", whole, restarted)
	}
}

// offsetSetup is ffmpegSetup's, its film's times starting at 10 s.
func offsetSetup(t *testing.T) (*FFmpegMaker, Order) {
	t.Helper()
	m, o := ffmpegSetup(t)
	ins, _ := m.Path(context.Background(), "", "")
	in := ins[0]
	gen := exec.Command(m.FFmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=25:duration=20",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=20", "-c:v", "libx264", "-g", "50", "-c:a", "aac",
		"-output_ts_offset", "10", "-y", in)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f, err := files.NewLibraries([]string{strings.TrimSuffix(in, "/film.mkv")}).Open(in)
	if err != nil {
		t.Fatal(err)
	}
	o.Copy.Fingerprint, err = files.Fingerprint(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	// The file's own index, as read from it.
	m.Keyframes = func(context.Context, string) ([]int64, bool, error) {
		return []int64{10000, 12000, 14000, 16000, 18000, 20000, 22000, 24000, 26000, 28000}, true, nil
	}
	return m, o
}

// The same in MP4 segments, which a copied Matroska picture is sought
// for even from 0: a restart's segment carries the time the run from the
// start gave it.
func TestFFmpegMakerRemuxMP4StartOffset(t *testing.T) {
	m, o := offsetSetup(t)
	o.Segments = SegmentsMP4
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 10 {
		t.Errorf("%d segments, not 10", n)
	}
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
	first := firstPictureTime(t, init, save("0.mp4"))
	// Segment 7 (14 s into the film), far past what's made: a restart.
	if at := firstPictureTime(t, init, save("7.mp4")); math.Abs(at-first-14) > 0.2 {
		t.Fatalf("segment 7, restarted, at %.3f, segment 0 at %.3f: want 14 s apart", at, first)
	}
}
