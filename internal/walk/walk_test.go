package walk

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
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

// A walk that no longer finds a file where it read removes it at once (a
// move seen by a walk alone is then one change); what couldn't be read
// keeps its files: a title's folder, a library folder, one that reads as
// empty (a share not mounted). A whole walk tells the titles the index
// left for another try (Again).
func TestRemovedOnWalk(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	write(t, filepath.Join(root, "Up (2009)", "Up.mkv"), true)
	write(t, filepath.Join(root, "Alien (1979)", "Alien.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	again := []string{}
	w.Again = func(library string) []string { return again }
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	ctx := context.Background()
	if err := w.walk(ctx); err != nil {
		t.Fatal(err)
	}
	next(t, changes)
	os.RemoveAll(filepath.Join(root, "Up (2009)"))
	w.walk(ctx)
	if got := rels(w.Files("films")); !slices.Equal(got, []string{"Alien (1979)/Alien.mkv", "Heat (1995)/Heat.mkv"}) {
		t.Fatalf("after one walk: %v", got)
	}
	if c := next(t, changes); !slices.Equal(c.Titles, []string{"Up (2009)"}) {
		t.Errorf("told: %v", c.Titles)
	}
	// A title's folder that can't be read keeps its files.
	alien := filepath.Join(root, "Alien (1979)")
	os.Chmod(alien, 0)
	w.walk(ctx)
	w.walk(ctx)
	os.Chmod(alien, 0o700)
	if got := rels(w.Files("films")); len(got) != 2 {
		t.Errorf("an unreadable title folder: %v", got)
	}
	// Titles left for another try are told at a whole walk, nothing else
	// having changed.
	again = []string{"Heat (1995)"}
	w.walk(ctx)
	if c := next(t, changes); !slices.Equal(c.Titles, []string{"Heat (1995)"}) || !c.Complete {
		t.Errorf("told again: %v", c.Titles)
	}
	again = nil
	// A library folder that reads as empty keeps its files, then counts
	// what it holds again.
	os.RemoveAll(filepath.Join(root, "Heat (1995)"))
	os.RemoveAll(alien)
	w.walk(ctx)
	if got := rels(w.Files("films")); len(got) != 2 {
		t.Errorf("an empty library folder: %v", got)
	}
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	w.walk(ctx)
	if got := rels(w.Files("films")); !slices.Equal(got, []string{"Heat (1995)/Heat.mkv"}) {
		t.Errorf("the library folder back: %v", got)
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
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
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

// A folder renamed where no event tells it (a share's own side): one walk
// tells both titles at once, the old one gone and the new one there, so
// the index finds the file again by its fingerprint in that pass.
func TestRenameOneWalk(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	ctx := context.Background()
	w.walk(ctx)
	next(t, changes)
	if err := os.Rename(filepath.Join(root, "Heat (1995)"), filepath.Join(root, "Heat 1995")); err != nil {
		t.Fatal(err)
	}
	w.walk(ctx)
	c := next(t, changes)
	if !slices.Equal(c.Titles, []string{"Heat (1995)", "Heat 1995"}) || !slices.Equal(rels(c.Files), []string{"Heat 1995/Heat.mkv"}) {
		t.Errorf("told: %v, files %v", c.Titles, rels(c.Files))
	}
}

// A folder an event names that's gone counts as deleted, its files with
// it; not when its library folder is gone or empty too (a share not
// mounted): its files stay as they were.
func TestEventFolderGone(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	write(t, filepath.Join(root, "Up (2009)", "Up.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	ctx := context.Background()
	w.walk(ctx)
	next(t, changes)
	away := t.TempDir()
	for _, title := range []string{"Heat (1995)", "Up (2009)"} {
		os.Rename(filepath.Join(root, title), filepath.Join(away, title))
	}
	w.events = &events{fd: -1, byWatch: map[int]string{}, byFolder: map[string]int{},
		changed: map[string]bool{filepath.Join(root, "Heat (1995)"): true}}
	w.dirty(ctx)
	if got := rels(w.Files("films")); len(got) != 2 {
		t.Fatalf("the library folder empty: %v", got)
	}
	// The library folder holds something again: a folder gone is gone.
	os.Rename(filepath.Join(away, "Up (2009)"), filepath.Join(root, "Up (2009)"))
	w.events.changed = map[string]bool{filepath.Join(root, "Heat (1995)"): true}
	w.dirty(ctx)
	if got := rels(w.Files("films")); !slices.Equal(got, []string{"Up (2009)/Up.mkv"}) {
		t.Errorf("a folder gone: %v", got)
	}
}

// A library folder set as a link to the real one: walked where it leads,
// its files named under the folder as set, and an episode added there
// told by an event.
func TestLinkedLibraryFolder(t *testing.T) {
	real := t.TempDir()
	write(t, filepath.Join(real, "Heat (1995)", "Heat.mkv"), true)
	root := filepath.Join(t.TempDir(), "films")
	if err := os.Symlink(real, root); err != nil {
		t.Fatal(err)
	}
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	c := next(t, changes)
	if got := rels(c.Files); !slices.Equal(got, []string{"Heat (1995)/Heat.mkv"}) {
		t.Fatalf("first walk: %v", got)
	}
	if p := c.Files[0].Path(); p != filepath.Join(root, "Heat (1995)", "Heat.mkv") {
		t.Errorf("path: %s", p)
	}
	write(t, filepath.Join(real, "Heat (1995)", "Heat.srt.mkv"), false)
	c = next(t, changes)
	if !slices.Contains(rels(c.Files), "Heat (1995)/Heat.srt.mkv") {
		t.Fatalf("added: %v", rels(c.Files))
	}
}

// Overfin's own folders inside a library folder are left out, even
// reached through a link; a library folder that is one of them holds
// nothing.
func TestOwnFoldersLeftOut(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	write(t, filepath.Join(root, "overfin", "cache", "seg.mkv"), true)
	write(t, filepath.Join(data, "store.mkv"), true)
	if err := os.Symlink(data, filepath.Join(root, "Data")); err != nil {
		t.Fatal(err)
	}
	own := []string{filepath.Join(root, "overfin"), data}
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	// files.Own, for this walker alone: other tests' walkers read it.
	w.owned = func(p string) bool {
		real, err := filepath.EvalSymlinks(p)
		return err == nil && slices.ContainsFunc(own, func(o string) bool {
			return real == o || strings.HasPrefix(real, o+string(filepath.Separator))
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	c := next(t, changes)
	if got := rels(c.Files); !slices.Equal(got, []string{"Heat (1995)/Heat.mkv"}) {
		t.Fatalf("walked: %v", got)
	}
}

// An event on a library folder that reads as empty (a share unmounted
// from it) keeps its files, as the whole walk does.
func TestEventOnEmptyLibraryFolderKeepsFiles(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	write(t, filepath.Join(root, "Loose.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	ctx := context.Background()
	if err := w.walk(ctx); err != nil {
		t.Fatal(err)
	}
	<-changes
	os.RemoveAll(filepath.Join(root, "Heat (1995)"))
	os.Remove(filepath.Join(root, "Loose.mkv"))
	w.events = &events{fd: -1, byWatch: map[int]string{}, byFolder: map[string]int{}, changed: map[string]bool{root: true}}
	if err := w.dirty(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(w.Files("films")); n != 2 {
		t.Fatalf("%d files left, want 2", n)
	}
}

// A folder renamed is watched under its new name, it and the folders in
// it; a new folder under its old name is watched too (a moved folder's
// watch kept its old name, and a new one there was never watched).
func TestEventsAfterRename(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Dark (2017)", "Season 1", "Dark - S01E01.mkv"), true)
	changes := make(chan Change, 10)
	w := newWalker(root, changes)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	next(t, changes)

	os.Rename(filepath.Join(root, "Dark (2017)"), filepath.Join(root, "Dark 2017"))
	next(t, changes)
	write(t, filepath.Join(root, "Dark 2017", "Season 1", "Dark - S01E02.mkv"), false)
	if c := next(t, changes); !slices.Contains(rels(c.Files), "Dark 2017/Season 1/Dark - S01E02.mkv") {
		t.Fatalf("added under the new name: %v", rels(c.Files))
	}
	write(t, filepath.Join(root, "Dark (2017)", "Season 1", "Dark - S01E01.mkv"), false)
	next(t, changes)
	write(t, filepath.Join(root, "Dark (2017)", "Season 1", "Dark - S01E03.mkv"), false)
	if c := next(t, changes); !slices.Contains(rels(c.Files), "Dark (2017)/Season 1/Dark - S01E03.mkv") {
		t.Fatalf("added under the old name: %v", rels(c.Files))
	}
}

// A whole walk that fails (the libraries can't be read) is tried again in
// a moment, not every second.
func TestFailedWalkWaits(t *testing.T) {
	var calls atomic.Int32
	w := &Walker{
		Libraries: func(context.Context) ([]Library, error) {
			calls.Add(1)
			return nil, errors.New("database locked")
		},
		Changed: func(context.Context, Change) {},
		Every:   time.Hour, Settle: 300 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
	defer cancel()
	w.Run(ctx)
	if n := calls.Load(); n > 1 {
		t.Errorf("tried %d times in 3.5 s", n)
	}
}
