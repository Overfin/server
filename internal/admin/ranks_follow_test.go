package admin

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/valuation"
)

// New weights saved in Valuation re-rank the titles at once (title
// pages show the rank, libraries sort by it), not at KeepRanks' next tick
// up to 10 minutes later.
func TestRanksFollowNewWeights(t *testing.T) {
	ctx := context.Background()
	p, b, db, _ := signedInPanel(t)
	_, prof, _ := db.CreateAccount(ctx, "person-1", store.NewOwner{Name: "Main"})
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	db.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(0), Kind: "movie", Name: "Ignored", SortName: "ignored", TMDB: "1", RuntimeMs: 6_000_000},
		{ID: id(1), Kind: "movie", Name: "Watched", SortName: "watched", TMDB: "2", RuntimeMs: 6_000_000},
	}, 1)
	db.RefreshTitleKeys(ctx)
	db.RecordPlay(ctx, prof.ID, "movie/tmdb/2", id(1), 0, true, time.Now())

	zero := `"audience":0,"followed":0,"favorites":0,"watchlist":0,"requested":0,"rating":0,"newRelease":0,"popularity":0`
	put := func(body string) {
		t.Helper()
		if rec := b.do("PUT", "/admin/api/valuation", body, nil); rec.Code != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	put(`{"weights":{"watchTime":10,` + zero + `}}`)
	if err := p.writeRanks(ctx); err != nil { // KeepRanks' tick
		t.Fatal(err)
	}
	if r, _, _ := db.RankOf(ctx, "movie/tmdb/2"); r.Rank != 1 {
		t.Fatalf("before: the watched film is #%d", r.Rank)
	}
	put(`{"weights":{"watchTime":0,` + zero + `}}`)
	saved, _ := db.ValuationWeights(ctx)
	m, _ := p.measured(ctx)
	want := ranksOf(m.Scored(valuation.Weights(saved)))
	for key, w := range want {
		if got, _, _ := db.RankOf(ctx, key); got != w {
			t.Errorf("%s: rank %d kept, the new weights make it %d", key, got.Rank, w.Rank)
		}
	}
}
