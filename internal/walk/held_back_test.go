package walk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A held file put back where it was, its folder not read again (no file
// events): it stays counted and isn't held any more, so it keeps no pass
// due until the next whole walk.
func TestHeldFilePutBack(t *testing.T) {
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
	growing := filepath.Join(root, "Heat (1995)", "Extras", "Heat 1080p.mkv")
	write(t, growing, false)
	w.walk(ctx) // old held, new settling
	if _, held := w.held[old]; !held {
		t.Fatal("the gone file isn't held")
	}
	write(t, old, true) // put back
	w.dirty(ctx)        // no folder to read
	if _, held := w.held[old]; held {
		t.Error("the file put back is still held")
	}
	if _, counted := w.files[old]; !counted {
		t.Error("the file put back isn't counted")
	}
}
