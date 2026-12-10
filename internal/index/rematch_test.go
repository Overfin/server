package index

import (
	"context"
	"sync"
	"testing"
	"time"

	rtmdb "github.com/C0PT3R/reelid/tmdb"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/walk"
)

// blocking holds the first Details asked until released.
type blocking struct {
	*fakeTMDB
	once     sync.Once
	entered  chan struct{}
	released chan struct{}
}

func (b *blocking) Details(ctx context.Context, kind rtmdb.Kind, id int) (*rtmdb.Details, error) {
	b.once.Do(func() { close(b.entered); <-b.released })
	return b.fakeTMDB.Details(ctx, kind, id)
}

// A change indexed while Rematch waits for the builder isn't undone by it:
// the index is read once Rematch has the builder.
func TestRematchAfterAChange(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	a := file("Heat (1995)/Heat (1995) Bluray-1080p.mkv")
	n := file("Heat (1995)/Heat (1995) Bluray-2160p.mkv")
	var mu sync.Mutex
	walked := []walk.File{a}
	b.Files = func(string) []walk.File { mu.Lock(); defer mu.Unlock(); return walked }
	b.Changed(ctx, change(a))
	rows, _ := st.IndexFiles(ctx, "", "")
	item := rows[a.Path()].ItemID
	if err := st.PutMediaLibrary(ctx, store.MediaLibrary{ID: "lib", Name: "Films", Kind: "films", Folders: []string{root}}); err != nil {
		t.Fatal(err)
	}
	bl := &blocking{fakeTMDB: &fakeTMDB{}, entered: make(chan struct{}), released: make(chan struct{})}
	b.Source = bl
	mu.Lock()
	walked = []walk.File{a, n}
	mu.Unlock()
	var wg sync.WaitGroup
	wg.Go(func() { b.Changed(ctx, change(a, n)) })
	<-bl.entered
	wg.Go(func() { b.Rematch(ctx, []string{item}) })
	time.Sleep(300 * time.Millisecond) // Rematch waits for the builder
	close(bl.released)
	wg.Wait()
	rows, _ = st.IndexFiles(ctx, "", "")
	if _, ok := rows[n.Path()]; !ok {
		t.Errorf("the new version's file left the index: %d rows", len(rows))
	}
}

// Rematch indexes the folder as the walk has it: its subtitles kept.
func TestRematchKeepsSubtitles(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	walked := []walk.File{file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"), file("Heat (1995)/Heat (1995) Bluray-1080p.en.forced.srt")}
	b.Files = func(string) []walk.File { return walked }
	b.Changed(ctx, change(walked...))
	if err := st.PutMediaLibrary(ctx, store.MediaLibrary{ID: "lib", Name: "Films", Kind: "films", Folders: []string{root}}); err != nil {
		t.Fatal(err)
	}
	p := root + "/Heat (1995)/Heat (1995) Bluray-1080p.mkv"
	files, _ := st.IndexFiles(ctx, "", "")
	if len(files[p].Subtitles) != 1 {
		t.Fatalf("subtitles before: %+v", files[p].Subtitles)
	}
	if err := b.Rematch(ctx, []string{files[p].ItemID}); err != nil {
		t.Fatal(err)
	}
	files, _ = st.IndexFiles(ctx, "", "")
	if len(files[p].Subtitles) != 1 {
		t.Errorf("subtitles after Rematch: %+v", files[p].Subtitles)
	}
}

// Before the walk holds a folder (its first walk not over), Rematch
// leaves it as it is.
func TestRematchBeforeTheWalk(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	a := file("Heat (1995)/Heat (1995) Bluray-1080p.mkv")
	b.Files = func(string) []walk.File { return nil }
	b.Changed(ctx, change(a))
	if err := st.PutMediaLibrary(ctx, store.MediaLibrary{ID: "lib", Name: "Films", Kind: "films", Folders: []string{root}}); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.IndexFiles(ctx, "", "")
	if err := b.Rematch(ctx, []string{rows[a.Path()].ItemID}); err != nil {
		t.Fatal(err)
	}
	if rows, _ = st.IndexFiles(ctx, "", ""); len(rows) != 1 {
		t.Errorf("rows after a Rematch before the walk: %d", len(rows))
	}
}
