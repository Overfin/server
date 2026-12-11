package marks

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/overfin/server/internal/mediatest"
)

// Overfin's own pictures read the file it holds open as its sniffed type
// only: a "film" that's a concat list naming another descriptor Overfin
// holds open isn't followed; a real video still gives its pictures.
func TestOwnPicturesReadOnlyTheFile(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	video := filepath.Join(dir, "a.mkv")
	if out, err := exec.Command(ff, "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=s=320x180:r=10:d=30",
		"-g", "10", "-c:v", "libx264", video).CombinedOutput(); err != nil {
		t.Skipf("no test video: %v %s", err, out)
	}
	held, err := os.Open(video)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	k := &Keeper{FFmpeg: ff, CacheDir: t.TempDir()}
	path := func(f *os.File) string { return fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), f.Fd()) }

	if p, _ := k.ownPictures(context.Background(), path(held), "1a-0123456789abcdef0123456789abcdef"); len(p) < 3 {
		t.Fatalf("a video's own pictures: %d", len(p))
	}
	list := filepath.Join(dir, "list.mkv")
	if err := os.WriteFile(list, fmt.Appendf(nil, "ffconcat version 1.0\nfile %d\n", held.Fd()), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := os.Open(list)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if p, _ := k.ownPictures(context.Background(), path(l), "1b-0123456789abcdef0123456789abcdef"); p != nil {
		t.Errorf("pictures of the descriptor a concat list names: %d", len(p))
	}
}

// A film whose cover picture ffmpeg lists before its picture gets
// pictures of the film, not of the cover.
func TestOwnPicturesSkipTheCover(t *testing.T) {
	video := mediatest.CoverFirst(t, t.TempDir(), 30)
	f, err := os.Open(video)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	k := &Keeper{FFmpeg: "ffmpeg", CacheDir: t.TempDir()}
	if p, _ := k.ownPictures(context.Background(), fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), f.Fd()), "1a-0123456789abcdef0123456789abcdef"); len(p) < 3 {
		t.Errorf("pictures: %d", len(p))
	}
}

// An ffmpeg that fails says so: the unit's recaps weren't looked for.
func TestOwnPicturesFailureSaid(t *testing.T) {
	video := mediatest.CoverFirst(t, t.TempDir(), 30)
	f, err := os.Open(video)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	k := &Keeper{FFmpeg: "/bin/false", CacheDir: t.TempDir()}
	if p, err := k.ownPictures(context.Background(), fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), f.Fd()), "1a-0123456789abcdef0123456789abcdef"); err == nil {
		t.Errorf("a failed ffmpeg: %d pictures, no error", len(p))
	}
}
