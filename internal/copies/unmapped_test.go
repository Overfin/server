package copies

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/jellyfin"
	"github.com/overfin/server/internal/store"
)

// A file whose probe is kept already (a twin: the same data imported
// again under another name), first seen while Jellyfin lists none of its
// tracks: its copy has none mapped. Once Jellyfin lists them, the next
// pass maps them, its probe as it was.
func TestUnmappedCopyMappedLater(t *testing.T) {
	ctx := context.Background()
	k, db, media := keeperSetup(t)
	path := filepath.Join(media, "b.mkv")
	write(t, path, []byte("the same data as before"))
	libs, _ := k.Libraries(ctx)
	f, err := libs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := files.Cache{DB: db}.Fingerprint(ctx, id(1), id(1), f, time.Now())
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	_, raw := fixture(t, "handmade-dv-atmos")
	if err := db.PutCopyProbe(ctx, store.CopyProbe{Fingerprint: fp, ProbeVersion: Version, MediaType: "video/mp4", Size: 5, Raw: raw}, time.Now()); err != nil {
		t.Fatal(err)
	}
	bare := jellyfin.VideoFile{ItemID: id(1), SourceID: id(1), Path: path, Container: "mkv", Parts: 1}
	k.Files = fakeFiles{bare}.list
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	if c, ok, _ := db.CopyOf(ctx, id(1), id(1)); !ok || c.Minimal || len(c.Streams) != 0 {
		t.Fatalf("before Jellyfin lists its tracks: %+v %v", c.Streams, ok)
	}
	// Its own tracks only, as the file before: nothing beside it changed.
	listed := atmosFile()
	listed.ItemID, listed.SourceID, listed.Path = id(1), id(1), path
	listed.Streams = slices.DeleteFunc(listed.Streams, func(s jellyfin.MediaStream) bool { return s.IsExternal })
	k.Files = fakeFiles{listed}.list
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	c, ok, _ := db.CopyOf(ctx, id(1), id(1))
	if !ok || c.Minimal || c.Streams["a1"] != 2 || c.Streams["v"] != 1 {
		t.Fatalf("once Jellyfin lists them: %+v %v", c.Streams, ok)
	}
}
