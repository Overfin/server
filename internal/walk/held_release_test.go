package walk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// An upgrade's new file deleted before it settles (download cancelled,
// or moved away): the held old file goes in that same pass, not left
// counted until the next whole walk.
func TestHeldFileReleasedWhenItsUpgradeGoes(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "Heat (1995)", "Heat 720p.mkv")
	write(t, old, true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	ctx := context.Background()
	w.walk(ctx)
	next(t, changes)
	os.Remove(old)
	growing := filepath.Join(root, "Heat (1995)", "Heat 1080p.mkv")
	write(t, growing, false)
	w.walk(ctx) // old held, new settling
	os.Remove(growing)
	w.dirty(ctx) // the settling file is gone
	_, stillCounted := w.files[old]
	if stillCounted {
		t.Errorf("the gone file stays counted (pending %v)", w.pending())
	}
}
