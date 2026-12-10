package api_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/store"
)

// A title's page lists 16 copies at most (the API's specification), this
// server's first: a paired server's copy past them isn't listed.
func TestPageCopiesAtMostSixteen(t *testing.T) {
	ctx := context.Background()
	x := pairForPlay(t)
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	var items []store.CatalogItem
	for i := range wire.MaxCopies {
		items = append(items, store.CatalogItem{ID: id(0xa00 + i), Kind: "movie", Name: "Heat", SortName: "heat", TMDB: "949", LibraryID: id(0xa1)})
	}
	if err := x.stA.PutCatalog(ctx, items, 1); err != nil {
		t.Fatal(err)
	}
	for i := range wire.MaxCopies {
		putCopy(t, x.stA, id(0xa00+i), fmt.Sprintf("c%021d", i), 1)
	}
	x.stA.RefreshTitleKeys(ctx)

	var page struct {
		Copies []wire.Copy
		Peers  []string
	}
	if status := get(t, x.srvA, "/api/v1/titles/title_movie_tmdb_949", &page); status != 200 {
		t.Fatalf("A's title page: %d", status)
	}
	if len(page.Copies) != wire.MaxCopies || len(page.Peers) != 0 {
		t.Fatalf("%d copies listed, %d of them paired servers': want %d, none", len(page.Copies), len(page.Peers), wire.MaxCopies)
	}
}
