package store

import (
	"context"
	"strings"
	"testing"
)

// A title TMDB doesn't know is searched by its own name, which was
// compared as SQLite's lower() made it (accents kept, A to Z only) with
// the folded query (accents gone): an accented own name was never found,
// typed exactly.
func TestSearchOwnNameAccents(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	items := []CatalogItem{
		{ID: id(0), Kind: "series", Name: "Les Pêcheurs du Québec", SortName: "p"},
		{ID: id(1), Kind: "movie", Name: "ÉCOLE", SortName: "e"},
	}
	// Enough others that the index of names is read, not every title.
	for n := 2; n < 20; n++ {
		items = append(items, CatalogItem{ID: id(n), Kind: "movie", Name: "Other " + string(rune('a'+n)), SortName: "o"})
	}
	if err := s.PutCatalog(ctx, items, 1); err != nil {
		t.Fatal(err)
	}
	s.RefreshTitleKeys(ctx)
	searchFinds(t, s, map[string]string{"Pêcheurs du Québec": "item/" + id(0), "école": "item/" + id(1), "pecheurs": "item/" + id(0)})
}

// Items an older Overfin indexed are folded by migration 172.
func TestSearchOwnNameAccentsUpgraded(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, 171)
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	if _, err := s.db.ExecContext(ctx, `INSERT INTO catalog_items (id, kind, name, sort_name, seen, rating) VALUES (?, 'series', 'Les Pêcheurs du Québec', 'p', 1, '')`, id(0)); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	s.RefreshTitleKeys(ctx)
	searchFinds(t, s, map[string]string{"Pêcheurs du Québec": "item/" + id(0), "quebec": "item/" + id(0)})
}

func searchFinds(t *testing.T, s *Store, want map[string]string) {
	t.Helper()
	for q, w := range want {
		got, err := s.SearchLibrary(context.Background(), q, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0] != w {
			t.Errorf("%q: %v, want [%s]", q, got, w)
		}
	}
}
