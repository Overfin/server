package catalog

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// The artwork kept on disk includes the library's collections' poster and
// backdrop, and the pictures of what's in TMDB's lists (Discover), though
// no library has it.
func TestArtworkWanted(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: "a1000000000000000000000000000000", Kind: "movie", Name: "One", SortName: "one", TMDB: "1", LibraryID: "f1000000000000000000000000000000"},
	}, 1)
	st.RefreshTitleKeys(ctx)
	now := time.Now()
	if err := st.SetCollection(ctx, store.Collection{ID: 10, Name: "Saga", Poster: "/sagaposter1.jpg", Backdrop: "/sagaback123.jpg", Parts: []string{"1"}},
		[]store.Title{{Kind: "movie", TMDB: "1", Name: "One"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.PutTitles(ctx, []store.Title{{Kind: "movie", TMDB: "2", Name: "Two", Poster: "/twoposter12.jpg", Backdrop: "/twoback1234.jpg"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetList(ctx, "trending", "movie", []string{"2"}); err != nil {
		t.Fatal(err)
	}
	wanted, err := (&LibraryArtwork{Store: st}).wanted(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []images.TMDBRef{{Type: "poster", Path: "/sagaposter1.jpg"}, {Type: "backdrop", Path: "/sagaback123.jpg"},
		{Type: "poster", Path: "/twoposter12.jpg"}, {Type: "backdrop", Path: "/twoback1234.jpg"}} {
		if !slices.Contains(wanted, ref) {
			t.Errorf("not kept: %v (%v)", ref, wanted)
		}
	}
}
