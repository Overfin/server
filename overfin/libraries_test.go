package overfin

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The folder chooser lists the folders Overfin sees, but files and the
// backend image's own folders (Overfin's data and secrets, Jellyfin's
// settings): they aren't media.
func TestBrowseLeavesOutBackendFolders(t *testing.T) {
	root := t.TempDir()
	own := map[string]bool{}
	for _, d := range []string{"media", "secrets", "config", "data", "cache", "pairing"} {
		os.Mkdir(filepath.Join(root, d), 0o700)
		if d != "media" {
			own[filepath.Join(root, d)] = true
		}
	}
	os.WriteFile(filepath.Join(root, "a file"), []byte("x"), 0o600)
	got, err := libraries{own: own}.Browse(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{filepath.Join(root, "media")}) {
		t.Errorf("backend: %v, want only media", got)
	}
	if got, _ := (libraries{}).Browse(context.Background(), root); len(got) != 6 {
		t.Errorf("none left out: %v, want all six", got)
	}
	if _, err := (libraries{}).Browse(context.Background(), filepath.Join(root, "nowhere")); err == nil {
		t.Error("a folder that isn't there")
	}
	if _, err := (libraries{}).Browse(context.Background(), "relative"); err == nil {
		t.Error("a relative path")
	}
}
