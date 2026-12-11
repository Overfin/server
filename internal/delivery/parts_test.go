package delivery

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/files"
)

// A stacked film is never served or copied as its first file: its file
// refused, a remux or a copied picture converted, its sound too.
func TestPlanStackedFilm(t *testing.T) {
	m := &fakeMaker{enc: allEncoders}
	e := &Executor{Maker: m, Path: func(context.Context, string, string) (string, error) { return "", nil },
		Libraries:   func(context.Context) (files.Libraries, error) { return files.Libraries{}, nil },
		Fingerprint: func(context.Context, string, string, *files.File) (string, error) { return "", nil }}
	c := sdrCopy()
	c.Parts = 2
	_, err := e.Plan(context.Background(), c, Request{Play: wire.PlayRequest{Delivery: wire.DeliveryFile}, Own: true})
	refusedWith(t, err, http.StatusConflict, "several-files")
	p := plan(t, e, c, Request{Play: wire.PlayRequest{Delivery: wire.DeliveryRemux, MediaType: "video/mp4", AudioTrack: "a2"}})
	if o := p.Order(); p.Kind != KindTranscode || !p.VideoConverted || !p.AudioConverted || o.Video.Copy || o.Video.Codec != "h264" ||
		o.Audio.Copy || o.Audio.Codec != "aac" || o.Audio.Index != 2 {
		t.Errorf("remux: %+v %+v %+v", p, o.Video, o.Audio)
	}
	p = plan(t, e, c, Request{Play: wire.PlayRequest{Delivery: wire.DeliveryTranscode,
		Transcode: &wire.TranscodeTargets{VideoCodec: wire.CodecCopy, AudioCodec: "aac"}}})
	if o := p.Order(); o.Video.Copy || o.Audio.Copy {
		t.Errorf("copy asked: %+v %+v", o.Video, o.Audio)
	}
}

// stackedSetup is ffmpegSetup's film (8 s) as a stacked film's first
// part, a second part of 6 s beside it (another picture, testsrc2), the
// copy as long as both, converted.
func stackedSetup(t *testing.T) (*FFmpegMaker, Order, []string) {
	t.Helper()
	m, o := ffmpegSetupOf(t, "8", "8", 14_000)
	ins, _ := m.Path(context.Background(), "", "")
	second := filepath.Join(filepath.Dir(ins[0]), "film-cd2.mkv")
	gen := exec.Command(m.FFmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25:duration=6",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=6", "-c:v", "libx264", "-g", "50", "-c:a", "aac", "-y", second)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	parts := []string{ins[0], second}
	m.Path = func(context.Context, string, string) ([]string, error) { return parts, nil }
	lengths := map[string]int64{o.Copy.Fingerprint: 8000}
	if f, err := files.NewLibraries([]string{filepath.Dir(second)}).Open(second); err == nil {
		fp, _ := files.Fingerprint(f)
		lengths[fp] = 6000
		f.Close()
	}
	m.PartLength = func(_ context.Context, fp string) (int64, bool, error) { ms, ok := lengths[fp]; return ms, ok, nil }
	o.Copy.Parts = 2
	o.Video = &VideoOrder{Codec: "h264", MaxHeight: 240, MaxBitrate: 500_000}
	o.Audio = &AudioOrder{Index: 1, Codec: "ac3", Channels: 2} // the test machine's ffmpeg may lack Overfin's AAC encoder
	return m, o, parts
}

// A stacked film plays whole: its last segment, in its second part, is
// made (its first file alone ended at 8 s).
func TestFFmpegMakerStackedFilm(t *testing.T) {
	m, o, _ := stackedSetup(t)
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if n := strings.Count(string(made.Playlist), "#EXTINF"); n != 3 {
		t.Fatalf("made: %d segments", n)
	}
	if segment(t, m, made.ID, "2.ts") == 0 {
		t.Fatal("the last segment, in the second part, empty")
	}
	// Its time is the film's: 12 s after the first segment's (both carry
	// the muxer's own offset), and its picture the second part's.
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		return
	}
	segment(t, m, made.ID, "0.ts")
	startOf := func(name string) float64 {
		t.Helper()
		out, err := exec.Command(probe, "-v", "error", "-show_entries", "format=start_time", "-of", "csv=p=0",
			filepath.Join(m.Dir, made.ID, name)).Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		return v
	}
	if d := startOf("s2.ts") - startOf("s0.ts"); d < 11.5 || d > 12.5 {
		t.Errorf("the last segment starts %.3f s after the first", d)
	}
	seg := filepath.Join(m.Dir, made.ID, "s2.ts")
	if os.Getenv("OVERFIN_KEEP_FRAME") != "" {
		exec.Command(m.FFmpeg, "-loglevel", "error", "-y", "-i", seg, "-frames:v", "1", "-update", "1", os.Getenv("OVERFIN_KEEP_FRAME")).Run()
	}
}

// A stacked film's parts are each sniffed: one of another type, a concat
// list, or a file starting with an ID3 tag refuses the play before ffmpeg
// runs; so does a copied picture or sound.
func TestStackedPartsChecked(t *testing.T) {
	m, o, parts := stackedSetup(t)
	copied := o
	copied.Audio = &AudioOrder{Index: 1, Copy: true}
	if _, err := m.Start(context.Background(), copied); AsRefusal(err) == nil {
		t.Errorf("copied sound: %v", err)
	}
	head, err := os.ReadFile(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"a concat list": []byte("ffconcat version 1.0\nfile '4'\n"),
		"an ID3 tag":    append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), head...),
		"another type":  append([]byte("\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomiso2"), make([]byte, 64)...),
	} {
		if err := os.WriteFile(parts[1], body, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Start(context.Background(), o); AsRefusal(err) == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
