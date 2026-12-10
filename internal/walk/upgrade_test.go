package walk

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// An upgrade: the old file deleted, the new one just written in its
// folder. The old one stays counted until the new one is, then both are
// told in one change, so the index finds the item the new file replaces.
func TestUpgradeOneChange(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat 720p.mkv"), true)
	write(t, filepath.Join(root, "Up (2009)", "Up.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	ctx := context.Background()
	w.walk(ctx)
	next(t, changes)

	os.Remove(filepath.Join(root, "Heat (1995)", "Heat 720p.mkv"))
	write(t, filepath.Join(root, "Heat (1995)", "Heat 1080p.mkv"), false)
	// And a plain deletion elsewhere, told at once.
	os.Remove(filepath.Join(root, "Up (2009)", "Up.mkv"))
	w.walk(ctx)
	c := next(t, changes)
	if !slices.Equal(c.Titles, []string{"Up (2009)"}) || !slices.Equal(rels(c.Files), []string{"Heat (1995)/Heat 720p.mkv"}) {
		t.Fatalf("while settling: titles %v, files %v", c.Titles, rels(c.Files))
	}
	time.Sleep(400 * time.Millisecond)
	w.dirty(ctx)
	c = next(t, changes)
	if !slices.Equal(c.Titles, []string{"Heat (1995)"}) || !slices.Equal(rels(c.Files), []string{"Heat (1995)/Heat 1080p.mkv"}) {
		t.Fatalf("settled: titles %v, files %v", c.Titles, rels(c.Files))
	}
}

// A new file that never settles holds a gone file of its title no longer
// than holdFor Settles.
func TestHeldNoLongerThanHoldFor(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat 720p.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	now := time.Now()
	w.now = func() time.Time { return now }
	ctx := context.Background()
	w.walk(ctx)
	next(t, changes)
	os.Remove(filepath.Join(root, "Heat (1995)", "Heat 720p.mkv"))
	growing := filepath.Join(root, "Heat (1995)", "Heat 1080p.mkv")
	for i := 0; i <= holdFor; i++ {
		os.WriteFile(growing, []byte(slices.Repeat([]byte("x"), i+2)), 0o600) // still changing
		os.Chtimes(growing, now, now)
		w.walk(ctx)
		if len(changes) > 0 {
			break
		}
		now = now.Add(w.Settle)
	}
	if len(changes) == 0 {
		t.Fatal("the gone file held past holdFor")
	}
	if c := next(t, changes); slices.Contains(rels(c.Files), "Heat (1995)/Heat 720p.mkv") {
		t.Errorf("still counted: %v", rels(c.Files))
	}
}
