package walk

import (
	"os"
	"path/filepath"
	"testing"
)

// A file whose name starts with two dots, right under a library, counts.
func TestTwoDotsNameCounts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "..x.mkv")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, ok := fileOf("films", dir, path); !ok || f.Rel != "..x.mkv" {
		t.Errorf("not counted: %+v %v", f, ok)
	}
}
