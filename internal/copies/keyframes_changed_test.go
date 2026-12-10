package copies

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/overfin/server/internal/media"
)

// A file replaced after the pass listed it (an upgrade under the same
// name) isn't read for the listed fingerprint: its keyframes would be
// kept as the old file's, for good if a twin keeps that fingerprint.
func TestKeyframesOfAReplacedFileNotKept(t *testing.T) {
	ctx := context.Background()
	k, db, mediaDir := keeperSetup(t)
	p := filepath.Join(mediaDir, "a.mkv")
	write(t, p, []byte("the new file, longer"))
	asked := 0
	k.Keyframes = func(context.Context, io.ReaderAt, int64) ([]int64, error) {
		asked++
		return []int64{0, 4000}, nil
	}
	libs, err := k.Libraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	old := version{f: media.VideoFile{ItemID: id(0), SourceID: id(0), Path: p}, fingerprint: "6-0123456789abcdef0123456789abcdef", size: 6, mod: 1}
	if err := k.keyframes(ctx, libs, []version{old}); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := db.Keyframes(ctx, old.fingerprint); ok || asked != 0 {
		t.Errorf("kept %v for the old fingerprint, read %d times", got, asked)
	}
}
