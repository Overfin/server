package marks

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/store"
)

type probedDB struct {
	Store
	probed map[store.Version]string
}

func (d *probedDB) ProbedVersions(context.Context) (map[store.Version]string, error) {
	return d.probed, nil
}
func (d *probedDB) PreviewFileOf(context.Context, string, string) (store.PreviewFile, bool, error) {
	return store.PreviewFile{}, false, nil
}
func (d *probedDB) SetPreviewFile(context.Context, store.PreviewFile, time.Time) error { return nil }

// Only a file still the one the copy index probed is marked: one replaced
// since (an upgrade, or anything else, under the same name) waits for the
// copy index to probe it, and one it never found a video in isn't read.
func TestListedOnlyTheFileProbed(t *testing.T) {
	lib := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(lib, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	same, swapped, unprobed := write("a.mkv", "the file probed"), write("b.mkv", "another file now"), write("c.mkv", "never probed")
	libs := files.NewLibraries([]string{lib})
	fl, err := libs.Open(same)
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := files.Fingerprint(fl)
	fl.Close()
	v := func(id string) store.Version { return store.Version{ItemID: id, SourceID: id} }
	db := &probedDB{probed: map[store.Version]string{v("a"): fp, v("b"): "1-" + "0123456789abcdef0123456789abcdef"}}
	k := &Keeper{DB: db, Files: func(_ context.Context, each func(media.VideoFile) bool) error {
		for id, p := range map[string]string{"a": same, "b": swapped, "c": unprobed} {
			each(media.VideoFile{ItemID: id, SourceID: id, Path: p})
		}
		return nil
	}}
	items := map[string]store.MarkItem{"a": {Kind: "movie"}, "b": {Kind: "movie"}, "c": {Kind: "movie"}}
	all, err := k.listed(context.Background(), libs, items, time.Now())
	if err != nil || len(all) != 1 || all[0].fp != fp || all[0].path != same {
		t.Fatalf("listed: %+v %v", all, err)
	}
}
