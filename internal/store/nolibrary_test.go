package store

import (
	"context"
	"testing"
)

// A copy with no library, for a profile limited to some: not allowed, and
// the other copies still judged (a NULL failed the whole read).
func TestAllowedItemsNoLibrary(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	bare, kept := "a2000000000000000000000000000000", "a3000000000000000000000000000000"
	lib := "f1000000000000000000000000000000"
	if err := s.PutCatalog(ctx, []CatalogItem{
		{ID: bare, Kind: "movie", Name: "M", SortName: "m", TMDB: "5"},
		{ID: kept, Kind: "movie", Name: "N", SortName: "n", TMDB: "6", LibraryID: lib},
	}, 1); err != nil {
		t.Fatal(err)
	}
	allowed, _, err := s.AllowedItems(ctx, Access{Libraries: []string{lib}}, []string{bare, kept})
	if err != nil {
		t.Fatal(err)
	}
	if allowed[bare] || !allowed[kept] {
		t.Errorf("allowed %v: want only the library's copy", allowed)
	}
}
