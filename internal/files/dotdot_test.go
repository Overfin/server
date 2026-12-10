package files

import (
	"os"
	"path/filepath"
	"testing"
)

// A name that starts with two dots, right under a library, is the
// library's; ".." itself, and what's under it, isn't.
func TestTwoDotsName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "..Film (2001).mkv")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := NewLibraries([]string{dir}).Open(path)
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	f.Close()
	for rel, want := range map[string]bool{"..": true, "../x": true, "..x": false, "..Film/a.mkv": false, "a/../b": false} {
		if got := Escapes(filepath.FromSlash(rel)); got != want {
			t.Errorf("Escapes(%q) = %v, want %v", rel, got, want)
		}
	}
}
