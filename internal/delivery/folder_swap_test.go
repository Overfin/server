package delivery

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/overfin/server/internal/files"
)

// OpenFile resolved the playback's real path (EvalSymlinks), then Lstat
// and opened it again by name. A folder on that path swapped for a link out
// of the libraries between the two was followed by both (O_NOFOLLOW guards
// the last part only), so SameFile passed and a file outside every library
// was served (SECURITY.md rule 78), to someone who can write in a library
// folder and gives the outside file's size and time to the one played. It
// took seconds; this tries for 10.
func TestOpenFileFolderSwapStaysInside(t *testing.T) {
	if testing.Short() {
		t.Skip("a race, tried for 10 seconds")
	}
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	outside := filepath.Join(root, "outside", "d")
	for _, d := range []string{filepath.Join(lib, "d"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := bytes.Repeat([]byte("SECRET!!"), 512)
	movie := bytes.Repeat([]byte("library!"), 512)
	when := time.Unix(1_700_000_000, 0)
	for p, b := range map[string][]byte{filepath.Join(lib, "d", "m.mkv"): movie, filepath.Join(outside, "m.mkv"): secret} {
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	libs := files.NewLibraries([]string{lib})
	e := &Executor{Libraries: func(context.Context) (files.Libraries, error) { return libs, nil }}
	real := filepath.Join(lib, "d", "m.mkv")
	if r, err := filepath.EvalSymlinks(real); err != nil || r != real {
		t.Fatalf("setup: %q %v", r, err)
	}
	s := &Started{Plan: &Plan{}, file: &opened{real: real, size: int64(len(movie)), mod: when.UnixNano()}}

	if err := os.Symlink(outside, filepath.Join(lib, "link")); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		d, bak, link := filepath.Join(lib, "d"), filepath.Join(lib, "d.bak"), filepath.Join(lib, "link")
		for !stop.Load() {
			os.Rename(d, bak)
			os.Rename(link, d)
			os.Rename(d, link)
			os.Rename(bak, d)
		}
	}()
	defer func() { stop.Store(true); <-done }()

	deadline := time.Now().Add(10 * time.Second)
	tries, opened := 0, 0
	for time.Now().Before(deadline) {
		tries++
		f, err := e.OpenFile(context.Background(), s)
		if err != nil {
			continue
		}
		opened++
		b, _ := io.ReadAll(f)
		f.Close()
		if bytes.HasPrefix(b, []byte("SECRET")) {
			t.Fatalf("OpenFile served a file outside the libraries (try %d, %d opened)", tries, opened)
		}
	}
	t.Logf("not reproduced in %d tries (%d opened)", tries, opened)
}
