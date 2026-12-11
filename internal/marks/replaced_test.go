package marks

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"

	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/streak"
)

type swapDB struct {
	Store
	put    map[string][]wire.CopySegment
	failed map[string]bool
}

func (d *swapDB) PutFileMarks(_ context.Context, fp, basis string, segs []wire.CopySegment, _ []store.Version, _ time.Time) error {
	d.put[fp] = segs
	return nil
}
func (d *swapDB) MarksFailed(_ context.Context, fp, basis string, _ time.Time) error {
	d.failed[fp] = true
	return nil
}

func swapVideo(t *testing.T, path, src string) {
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", src,
		"-t", "20", "-g", "20", "-c:v", "libx264", "-preset", "ultrafast", "-y", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("%v %s", err, out)
	}
}

// A file replaced at its path after the pass fingerprinted it (an upgrade
// under the same name) isn't read: its marks would be kept as the old
// file's. The next pass marks the new one.
func TestReplacedFileNotMarked(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib")
	os.MkdirAll(lib, 0o700)
	p := filepath.Join(lib, "film.mkv")
	swapVideo(t, p, "testsrc=size=320x180:rate=10")
	libs := files.NewLibraries([]string{lib})
	fl, err := libs.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	oldFP, _ := files.Fingerprint(fl)
	fl.Close()
	// replaced (an upgrade with the same name) before the unit runs
	swapVideo(t, p+".new.mkv", "color=c=black:size=320x180:rate=10")
	os.Rename(p+".new.mkv", p)
	fl, _ = libs.Open(p)
	newFP, _ := files.Fingerprint(fl)
	fl.Close()

	db := &swapDB{put: map[string][]wire.CopySegment{}, failed: map[string]bool{}}
	k := &Keeper{DB: db, FFmpeg: "/usr/bin/ffmpeg", FFprobe: "/usr/bin/ffprobe", CacheDir: filepath.Join(dir, "cache"),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	f := &file{fp: oldFP, path: p, item: "i", kind: "movie", versions: []store.Version{{ItemID: "i", SourceID: "i"}}}
	u := units([]*file{f})[0]
	n, err := k.run(context.Background(), libs, u, "", &streak.Pass{Suspects: &k.suspects})
	if err != nil || n != 0 || oldFP == newFP || len(db.put) != 0 || len(db.failed) != 0 {
		t.Errorf("run: %d %v; kept %v, failed %v", n, err, db.put, db.failed)
	}
}
