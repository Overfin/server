package api_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/store"
)

// A collection's count of films counts those only a paired server holds,
// as its page lists them.
func TestCollectionCountsPeerFilms(t *testing.T) {
	ctx := context.Background()
	var stB, stA *store.Store
	var b, a *msfp.Engine
	newServerWith(t, options{store: &stB, federation: &b, fedName: "Bee"})
	stB.PutCatalog(ctx, []store.CatalogItem{{ID: fmt.Sprintf("%032x", 2), Kind: "movie", Name: "Up", SortName: "up",
		TMDB: "14160", LibraryID: "films"}}, 1)
	stB.RefreshTitleKeys(ctx)
	item := fmt.Sprintf("%032x", 2)
	c := wire.Copy{DurationMs: 60_000, MediaType: "video/matroska", Size: 1000,
		Video:       &wire.VideoStream{Codec: "h264", Codecs: "avc1.640028", Width: 1920, Height: 1080, BitDepth: 8},
		AudioTracks: []wire.CopyAudio{{ID: "a1", Codec: "aac", Codecs: "mp4a.40.2", Channels: 2, Language: "en"}}}
	if err := stB.PutCopy(ctx, store.IndexedCopy{CopyID: fmt.Sprintf("v%026d", 2), ItemID: item, SourceID: item,
		Fingerprint: "x1-2", ETag: fmt.Sprintf("etag%018d", 2), Size: 1000, Parts: 1, Facts: c,
		Streams: map[string]int{"v": 0, "a1": 1}}); err != nil {
		t.Fatal(err)
	}
	stB.SetMediaLibraries(ctx, []store.MediaLibrary{{ID: "films", Name: "Films", Kind: "films"}})

	srvA, _ := newServerWith(t, options{store: &stA, federation: &a, fedName: "A"})
	stA.PutCatalog(ctx, []store.CatalogItem{{ID: fmt.Sprintf("%032x", 9), Kind: "movie", Name: "Heat", SortName: "heat",
		TMDB: "949", LibraryID: "mine"}}, 1)
	stA.RefreshTitleKeys(ctx)
	stA.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	now := time.Now()
	for _, f := range []struct{ tmdb, name string }{{"949", "Heat"}, {"14160", "Up"}} {
		stA.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: f.tmdb, Name: f.name, Year: 2000, Collection: 100}, []byte(`{}`), now)
		stA.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: f.tmdb}, map[string][]string{"US": {"G"}}, "2000-01-01", "2000-01-01", now)
	}
	stA.SetCollection(ctx, store.Collection{ID: 100, Name: "Saga", Parts: []string{"949", "14160"}}, nil, now)
	aOnB, bOnA := pairEngines(t, b, a)
	if err := b.SetOffers(ctx, aOnB.ID, []string{"films"}); err != nil {
		t.Fatal(err)
	}
	wantAll(t, a, bOnA.ID)
	var list struct {
		Items []struct {
			ID    string
			Films int
		}
	}
	if code := get(t, srvA, "/api/v1/collections", &list); code != 200 || len(list.Items) != 1 || list.Items[0].Films != 2 {
		t.Errorf("collections: %d %+v", code, list)
	}
}
