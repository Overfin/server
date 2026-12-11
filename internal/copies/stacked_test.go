package copies

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/msfp-io/msfp-go/describe"
	"github.com/overfin/server/internal/files"
)

// A stacked film's copy is as long as its parts together, each part
// probed; a part replaced is read again; a part unlike the first leaves
// the copy minimal (not played).
func TestKeeperStackedFilm(t *testing.T) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("no ffprobe")
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	ctx := context.Background()
	k, db, mediaDir := keeperSetup(t)
	k.Prober = &describe.Prober{FFprobe: ffprobe}
	dir := filepath.Join(mediaDir, "Films", "Heat (1995)")
	os.MkdirAll(dir, 0o700)
	cd1, cd2 := filepath.Join(dir, "Heat cd1.mkv"), filepath.Join(dir, "Heat cd2.mkv")
	film := func(path, seconds string, sound bool) {
		t.Helper()
		args := []string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25:duration=" + seconds}
		if sound {
			args = append(args, "-f", "lavfi", "-i", "sine=duration="+seconds, "-c:a", "aac")
		}
		args = append(args, "-c:v", "libx264", "-y", path)
		if out, err := exec.Command(ff, args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	film(cd1, "8", true)
	film(cd2, "6", true)
	k.Files = fakeFiles{{ItemID: id(0), SourceID: id(0), Path: cd1, Container: "mkv", Parts: 2, PartPaths: []string{cd1, cd2}}}.list
	length := func() (int64, bool) {
		t.Helper()
		if err := k.pass(ctx); err != nil {
			t.Fatal(err)
		}
		c, ok, err := db.CopyOf(ctx, id(0), id(0))
		if !ok || err != nil {
			t.Fatalf("no copy: %v", err)
		}
		if c.Parts != 2 || c.Facts.Parts != 2 || c.PreviewLayout != nil {
			t.Errorf("copy: %+v", c)
		}
		return c.Facts.DurationMs, c.Minimal
	}
	if ms, minimal := length(); minimal || ms < 13_800 || ms > 14_200 {
		t.Errorf("both parts: %d ms, minimal %v", ms, minimal)
	}
	f, _ := files.NewLibraries([]string{mediaDir}).Open(cd2)
	fp, _ := files.Fingerprint(f)
	f.Close()
	if ms, ok, _ := PartLength(ctx, db, fp); !ok || ms < 5_800 || ms > 6_200 {
		t.Errorf("the second part's length: %d %v", ms, ok)
	}
	film(cd2, "4", true)
	if ms, minimal := length(); minimal || ms < 11_800 || ms > 12_200 {
		t.Errorf("the second part replaced: %d ms, minimal %v", ms, minimal)
	}
	film(cd2, "4", false)
	if _, minimal := length(); !minimal {
		t.Error("a second part without sound: played as one")
	}
}
