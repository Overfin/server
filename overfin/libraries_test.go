package overfin

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/files"
)

// The folder chooser lists the folders Overfin sees, but files and
// Overfin's own folders (its data, secret key, cache): they aren't media.
func TestBrowseLeavesOutBackendFolders(t *testing.T) {
	root := t.TempDir()
	var own []string
	for _, d := range []string{"media", "secrets", "config", "data", "cache", "pairing"} {
		os.Mkdir(filepath.Join(root, d), 0o700)
		if d != "media" {
			own = append(own, filepath.Join(root, d))
		}
	}
	os.Mkdir(filepath.Join(root, "secrets", "inner"), 0o700)
	// A link into one is left out too.
	os.Symlink(filepath.Join(root, "secrets"), filepath.Join(root, "innocent"))
	os.WriteFile(filepath.Join(root, "a file"), []byte("x"), 0o600)
	saved := files.Own
	files.Own = own
	t.Cleanup(func() { files.Own = saved })
	got, err := libraries{}.Browse(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{filepath.Join(root, "media")}) {
		t.Errorf("backend: %v, want only media", got)
	}
	// Nor listed inside, asked for directly.
	if got, err := (libraries{}).Browse(context.Background(), filepath.Join(root, "secrets")); err == nil {
		t.Errorf("inside one: %v", got)
	}
	files.Own = saved
	if got, _ := (libraries{}).Browse(context.Background(), root); len(got) != 7 {
		t.Errorf("none left out: %v, want all seven", got)
	}
	if _, err := (libraries{}).Browse(context.Background(), filepath.Join(root, "nowhere")); err == nil {
		t.Error("a folder that isn't there")
	}
	if _, err := (libraries{}).Browse(context.Background(), "relative"); err == nil {
		t.Error("a relative path")
	}
}

// Overfin's own folders follow its settings, as real paths, so a native
// install keeps its data out of libraries as the image does.
func TestOwnFolders(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "var", "lib", "overfin")
	os.MkdirAll(real, 0o700)
	link := filepath.Join(dir, "state")
	os.Symlink(real, link)
	saved := config.KeyFile
	config.KeyFile = filepath.Join(dir, "keys", "overfin.key")
	defer func() { config.KeyFile = saved }()
	env := map[string]string{
		"OVERFIN_CACHE_DIR":    filepath.Join(dir, "cache"),
		"OVERFIN_LOCAL_SOCKET": filepath.Join(dir, "run", "backend.sock"),
	}
	cfg := &config.Config{Storage: config.Storage{Path: filepath.Join(link, "overfin.db")}}
	got := ownFolders(cfg, filepath.Join(dir, "overfin.toml"), func(k string) string { return env[k] })
	want := []string{real, filepath.Join(dir, "keys"), filepath.Join(dir, "cache"), os.TempDir(),
		filepath.Join(dir, "run"), filepath.Join(dir, "overfin.toml")}
	if real, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		want[3] = real
	}
	if !slices.Equal(got, want) {
		t.Errorf("own folders:\n got %q\nwant %q", got, want)
	}
}
