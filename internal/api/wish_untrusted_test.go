package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/store"
)

// A kids profile can't see an untrusted paired server's titles, so it may
// wish for one only that server has; Settle counted it as arrived
// (TitleInfo.Peers held untrusted peers), taking the wish off for good.
// It stays on the kid's wishlist now.
func TestKidWishNotArrivedThroughUntrustedPeer(t *testing.T) {
	ctx := context.Background()
	var stB, stA *store.Store
	var b, a *msfp.Engine
	newServerWith(t, options{store: &stB, federation: &b, fedName: "Bee"})
	stB.PutCatalog(ctx, []store.CatalogItem{{ID: fmt.Sprintf("%032x", 1), Kind: "movie", Name: "Heat", SortName: "heat",
		TMDB: "949", LibraryID: "films"}}, 1)
	stB.RefreshTitleKeys(ctx)
	item := fmt.Sprintf("%032x", 1)
	if err := stB.PutCopy(ctx, store.IndexedCopy{CopyID: fmt.Sprintf("v%026d", 1), ItemID: item, SourceID: item,
		Fingerprint: "x1-1", ETag: fmt.Sprintf("etag%018d", 1), Size: 1000, Parts: 1,
		Facts: wire.Copy{DurationMs: 60_000, MediaType: "video/matroska", Size: 1000,
			Video: &wire.VideoStream{Codec: "h264", Codecs: "avc1.640028", Width: 1920, Height: 1080, BitDepth: 8}},
		Streams: map[string]int{"v": 0}}); err != nil {
		t.Fatal(err)
	}
	stB.SetMediaLibraries(ctx, []store.MediaLibrary{{ID: "films", Name: "Films", Kind: "films"}})

	srvA, _ := newServerWith(t, options{store: &stA, federation: &a, fedName: "A", wishes: true})
	now := time.Now()
	film, _ := json.Marshal(store.TitleDetails{})
	stA.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "949", Name: "Heat", Year: 2000}, film, now)
	stA.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: "949"}, map[string][]string{"US": {"G"}}, "2000-01-01", "2000-01-01", now)

	code, body := post(t, srvA, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":6}`)
	if code != 201 {
		t.Fatalf("kids profile: %d %s", code, body)
	}
	var kid struct{ ID string }
	json.Unmarshal([]byte(body), &kid)
	post(t, srvA, "/api/v1/profiles/"+kid.ID+"/activate", `{}`)
	if code, body := put(t, srvA, "PUT", "/api/v1/me/wishlist/title_movie_tmdb_949", ""); code != 204 {
		t.Fatalf("kid wishes Heat (nobody has it yet): %d %s", code, body)
	}

	// Bee (untrusted) pairs and offers Heat.
	aOnB, bOnA := pairEngines(t, b, a)
	if err := b.SetOffers(ctx, aOnB.ID, []string{"films"}); err != nil {
		t.Fatal(err)
	}
	wantAll(t, a, bOnA.ID)

	var page struct {
		Availability string
		Playable     bool
	}
	get(t, srvA, "/api/v1/titles/title_movie_tmdb_949", &page)
	t.Logf("kid sees Heat as %q playable=%v", page.Availability, page.Playable)

	infos, _ := stA.TitleInfos(ctx, []string{"movie/tmdb/949"}, "2026-12-10", "")
	if ti := infos["movie/tmdb/949"]; ti != nil {
		t.Logf("peers %v items %v", ti.Peers, ti.Items)
	}
	arrivals := &api.WishArrivals{Store: stA, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := arrivals.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	var out wishlistOut
	get(t, srvA, "/api/v1/me/wishlist", &out)
	t.Logf("wishlist %+v", out)
	if len(out.Items) == 0 && page.Availability != "available" {
		t.Errorf("kid's wish for Heat settled as arrived though the kid can't get it (sees %q); arrived=%v", page.Availability, out.Arrived)
	}
}
