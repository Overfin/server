package previews

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A frame of a video ffmpeg makes here: a JPEG at most FrameMaxWidth
// wide, its height kept in proportion; none past the end.
func TestFrame(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "v.mkv")
	if out, err := exec.Command(ffmpeg, "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=s=2560x1080:r=10:d=6",
		"-c:v", "mpeg4", "-g", "10", path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := Frame(context.Background(), ffmpeg, f, 3, false)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || img.Width != FrameMaxWidth || img.Height != 810 {
		t.Errorf("%dx%d %v", img.Width, img.Height, err)
	}
	if _, err := Frame(context.Background(), ffmpeg, f, 60, false); err != ErrNoFrame {
		t.Errorf("past the end: %v", err)
	}
	if _, err := Frame(context.Background(), ffmpeg, f, -1, false); err != ErrNoFrame {
		t.Errorf("before the start: %v", err)
	}
}
