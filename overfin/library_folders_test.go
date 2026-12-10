package overfin

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/overfin/server/internal/files"
)

// Folders the walk and the file checks never read are refused when a
// library is added, not saved and silently ignored; so is another
// library's folder.
func TestLibraryFoldersRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	own := filepath.Join(dir, "data")
	os.MkdirAll(filepath.Join(own, "media"), 0o700)
	os.MkdirAll(filepath.Join(dir, "media", "films"), 0o700)
	saved := files.Own
	files.Own = []string{own}
	t.Cleanup(func() { files.Own = saved })
	l := libSetup(t)
	l.stat = os.Stat
	films := filepath.Join(dir, "media", "films")
	if err := l.Add(ctx, "Films", "films", []string{films}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		why    string
		folder string
	}{
		{"Overfin's own data folder", own},
		{"a folder under Overfin's own", filepath.Join(own, "media")},
		{"another library's folder again", films},
		{"another library's folder, written otherwise", films + "/"},
	} {
		if err := l.Add(ctx, "Other", "series", []string{c.folder}); err == nil {
			t.Errorf("%s (%s) accepted", c.why, c.folder)
			l.Remove(ctx, "Other")
		}
	}
	// Changing a library keeping its own folder is fine.
	if err := l.Change(ctx, "Films", "", []string{films}); err != nil {
		t.Errorf("Films keeping its folder: %v", err)
	}
}

// A link that leads into Overfin's own folders is refused too.
func TestLibraryLinkIntoOwnRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	own := filepath.Join(dir, "data")
	os.Mkdir(own, 0o700)
	link := filepath.Join(dir, "media")
	if err := os.Symlink(own, link); err != nil {
		t.Fatal(err)
	}
	saved := files.Own
	files.Own = []string{own}
	t.Cleanup(func() { files.Own = saved })
	l := libSetup(t)
	l.stat = os.Stat
	if err := l.Add(ctx, "Films", "films", []string{link}); err == nil {
		t.Errorf("%s, a link to Overfin's own %s, accepted", link, own)
	}
}
