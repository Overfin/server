package walk

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func write(t *testing.T, path string, old bool) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if old {
		past := time.Now().Add(-time.Hour)
		os.Chtimes(path, past, past)
	}
}

func rels(files []File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Rel)
	}
	return out
}

func newWalker(root string, changes chan Change) *Walker {
	return &Walker{
		Libraries: func(context.Context) ([]Library, error) {
			return []Library{{ID: "films", Folders: []string{root}}}, nil
		},
		Changed: func(_ context.Context, c Change) { changes <- c },
		Every:   time.Hour, Settle: 300 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func next(t *testing.T, changes chan Change) Change {
	t.Helper()
	select {
	case c := <-changes:
		return c
	case <-time.After(15 * time.Second):
		t.Fatal("no change told")
	}
	return Change{}
}

// The first walk counts what's there (hidden files and partial downloads
// left out); a file added later is counted once still, told by an event;
// a file deleted is removed, told by an event too.
func TestWalkAndEvents(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	write(t, filepath.Join(root, "Heat (1995)", ".hidden.mkv"), true)
	write(t, filepath.Join(root, "Up (2009).mkv.part"), true)
	write(t, filepath.Join(root, "Loose.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	c := next(t, changes)
	if got := rels(c.Files); !slices.Equal(got, []string{"Heat (1995)/Heat.mkv", "Loose.mkv"}) {
		t.Fatalf("first walk: %v", got)
	}
	if !c.Complete {
		t.Error("a whole walk's change not complete")
	}
	if !slices.Equal(c.Titles, []string{"Heat (1995)", "Loose.mkv"}) {
		t.Errorf("titles: %v", c.Titles)
	}

	// A new series folder, with a season and an episode in it.
	write(t, filepath.Join(root, "Dark (2017)", "Season 1", "Dark - S01E01.mkv"), false)
	c = next(t, changes)
	if c.Complete {
		t.Error("an event's change complete")
	}
	if !slices.Contains(rels(c.Files), "Dark (2017)/Season 1/Dark - S01E01.mkv") || !slices.Equal(c.Titles, []string{"Dark (2017)"}) {
		t.Fatalf("added: %v %v", rels(c.Files), c.Titles)
	}
	// An episode added to the watched season folder.
	write(t, filepath.Join(root, "Dark (2017)", "Season 1", "Dark - S01E02.mkv"), false)
	c = next(t, changes)
	if !slices.Contains(rels(c.Files), "Dark (2017)/Season 1/Dark - S01E02.mkv") {
		t.Fatalf("added to a season: %v", rels(c.Files))
	}
	// A folder renamed (a move): its file leaves in the same change as it
	// arrives under the new name.
	os.Rename(filepath.Join(root, "Heat (1995)"), filepath.Join(root, "Heat 1995"))
	c = next(t, changes)
	if got := rels(c.Files); slices.Contains(got, "Heat (1995)/Heat.mkv") || !slices.Contains(got, "Heat 1995/Heat.mkv") ||
		!slices.Contains(c.Titles, "Heat (1995)") || !slices.Contains(c.Titles, "Heat 1995") {
		t.Fatalf("renamed: %v %v", got, c.Titles)
	}
	// A deleted file.
	os.Remove(filepath.Join(root, "Loose.mkv"))
	c = next(t, changes)
	if slices.Contains(rels(c.Files), "Loose.mkv") || !slices.Equal(c.Titles, []string{"Loose.mkv"}) {
		t.Fatalf("deleted: %v %v", rels(c.Files), c.Titles)
	}
}

// A walk that no longer finds a file keeps it; a second walk that still
// doesn't removes it (a share's hiccup isn't a removal).
func TestRemovedOnSecondWalk(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	write(t, filepath.Join(root, "Up (2009)", "Up.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen, w.missing = map[string]File{}, map[string]seenFile{}, map[string]bool{}
	ctx := context.Background()
	if err := w.walk(ctx); err != nil {
		t.Fatal(err)
	}
	next(t, changes)
	os.RemoveAll(filepath.Join(root, "Up (2009)"))
	w.walk(ctx)
	if got := rels(w.Files("films")); len(got) != 2 {
		t.Fatalf("after one walk: %v", got)
	}
	w.walk(ctx)
	if got := rels(w.Files("films")); !slices.Equal(got, []string{"Heat (1995)/Heat.mkv"}) {
		t.Fatalf("after two walks: %v", got)
	}
	if c := next(t, changes); !slices.Equal(c.Titles, []string{"Up (2009)"}) {
		t.Errorf("told: %v", c.Titles)
	}
	// A library folder that can't be read keeps its files.
	os.RemoveAll(root)
	w.walk(ctx)
	w.walk(ctx)
	if got := rels(w.Files("films")); len(got) != 1 {
		t.Errorf("an unreadable library folder: %v", got)
	}
}

// A file still being written isn't counted until it's still.
func TestStillFirst(t *testing.T) {
	root := t.TempDir()
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen, w.missing = map[string]File{}, map[string]seenFile{}, map[string]bool{}
	ctx := context.Background()
	write(t, filepath.Join(root, "Heat.mkv"), false)
	w.walk(ctx)
	if len(w.Files("films")) != 0 {
		t.Fatal("counted while new")
	}
	time.Sleep(400 * time.Millisecond)
	w.dirty(ctx)
	if len(w.Files("films")) != 1 {
		t.Fatal("not counted once still")
	}
}

// Walked is told once, after the first walk's changes were told.
func TestWalked(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	walked := make(chan int, 10)
	w.Walked = func() { walked <- len(changes) }
	w.Every = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	select {
	case n := <-walked:
		if n != 1 {
			t.Errorf("walked before the change was told: %d told", n)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("walked not told")
	}
	time.Sleep(time.Second)
	if len(walked) != 0 {
		t.Error("walked told again")
	}
}
