package walk

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

// A library folder inside another library's folder: the walk gives its
// files to the deepest library folder, whatever order they are listed in
// (as files.Resolve does), so a library added later around an existing
// one doesn't take the inner library's files.
func TestNestedLibraryKeepsItsFiles(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "Series")
	write(t, filepath.Join(inner, "Dark (2017)", "Season 1", "Dark - S01E01.mkv"), true)
	write(t, filepath.Join(root, "Films", "Heat (1995)", "Heat.mkv"), true)
	w := &Walker{
		Libraries: func(context.Context) ([]Library, error) {
			return []Library{{ID: "series", Folders: []string{inner}}, {ID: "everything", Folders: []string{root}}}, nil
		},
		Every: time.Hour, Settle: time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		owned:  func(string) bool { return false },
	}
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	if err := w.walk(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.Files("series"); len(got) != 1 {
		t.Errorf("the inner library's files: %v; everything's: %v", rels(got), rels(w.Files("everything")))
	}
}

// The same folder in two libraries (saved before the panel refused it):
// events and whole walks agree on whose a file is.
func TestSameFolderTwiceAgrees(t *testing.T) {
	root := t.TempDir()
	libs := []Library{{ID: "a", Folders: []string{root}}, {ID: "b", Folders: []string{root}}}
	write(t, filepath.Join(root, "Heat (1995)", "Heat.mkv"), true)
	w := &Walker{
		Libraries: func(context.Context) ([]Library, error) { return libs, nil },
		Every:     time.Hour, Settle: time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		owned:  func(string) bool { return false },
	}
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	if err := w.walk(context.Background()); err != nil {
		t.Fatal(err)
	}
	byWalk := ""
	for _, f := range w.files {
		byWalk = f.Library
	}
	byEvent, _, _ := libraryOf(libs, filepath.Join(root, "Heat (1995)"))
	if byWalk != byEvent {
		t.Errorf("a whole walk gives the file to %q, an event to %q", byWalk, byEvent)
	}
}

// A library folder added inside another's: its files, counted already as
// the outer library's, move to it at the next walk, both libraries told.
func TestNestedLibraryAddedLater(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "Series")
	write(t, filepath.Join(inner, "Dark (2017)", "Season 1", "Dark - S01E01.mkv"), true)
	libs := []Library{{ID: "everything", Folders: []string{root}}}
	told := map[string][]string{}
	w := &Walker{
		Libraries: func(context.Context) ([]Library, error) { return libs, nil },
		Changed:   func(_ context.Context, c Change) { told[c.Library.ID] = append(told[c.Library.ID], c.Titles...) },
		Every:     time.Hour, Settle: time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		owned:  func(string) bool { return false },
	}
	w.files, w.seen = map[string]File{}, map[string]seenFile{}
	if err := w.walk(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.Files("everything"); len(got) != 1 {
		t.Fatalf("everything's files: %v", rels(got))
	}
	libs = append(libs, Library{ID: "series", Folders: []string{inner}})
	clear(told)
	if err := w.walk(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.Files("series"); len(got) != 1 || len(w.Files("everything")) != 0 {
		t.Errorf("series' files: %v; everything's: %v", rels(got), rels(w.Files("everything")))
	}
	if len(told["everything"]) == 0 || len(told["series"]) == 0 {
		t.Errorf("told: %v", told)
	}
}
