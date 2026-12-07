package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// A search through the index of names (migration 165) finds what the
// names now are: TMDB's, renamed; a name an admin gave, then took back;
// a file's own, renamed, then gone. Searches whose words are all shorter
// than three letters read its names one by one; those whose words most
// names hold read every title. Each finds the same either way.
func TestSearchIndexFollows(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	now := time.Now()
	put := func(items ...CatalogItem) {
		t.Helper()
		if err := s.PutCatalog(ctx, items, 1); err != nil {
			t.Fatal(err)
		}
		s.RefreshTitleKeys(ctx)
	}
	put(CatalogItem{ID: id(0), Kind: "movie", Name: "file name", SortName: "f", TMDB: "1"},
		CatalogItem{ID: id(1), Kind: "series", Name: "Les Bougon", SortName: "b"},
		CatalogItem{ID: id(2), Kind: "movie", Name: "Up", SortName: "u", TMDB: "2"})
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "1", Name: "Le Fabuleux Destin"}, []byte(`{}`), now)
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "2", Name: "Up"}, []byte(`{}`), now)
	search := func(q string) []string {
		t.Helper()
		var found [][]string
		// Through the index whatever it finds, as Overfin does, then
		// reading every title whatever the index finds.
		for _, share := range []int{1, 3, 1 << 30} {
			searchIndexShare = share
			got, err := s.SearchLibrary(ctx, q, 10, false)
			searchIndexShare = 3
			if err != nil {
				t.Fatal(err)
			}
			found = append(found, got)
		}
		if !slices.Equal(found[0], found[1]) || !slices.Equal(found[0], found[2]) {
			t.Errorf("%q: %v through the index, %v as Overfin does, %v reading every title", q, found[0], found[1], found[2])
		}
		return found[0]
	}
	expect := func(what, q string, want ...string) {
		t.Helper()
		if got := search(q); !slices.Equal(got, want) {
			t.Errorf("%s, %q: %v, want %v", what, q, got, want)
		}
		// A name left behind would be found, and dropped by the ranking:
		// the index would only grow.
		if off := searchIndexOff(t, s); off != 0 {
			t.Errorf("%s: the index is off by %d names", what, off)
		}
	}
	expect("TMDB's name", "fabuleux destin", "movie/tmdb/1")
	expect("a file's own", "bougon", "item/"+id(1))
	expect("a short word", "up", "movie/tmdb/2")
	expect("a short word and a long one", "le fab", "movie/tmdb/1")
	expect("a quote", `fab"`)

	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "1", Name: "Amélie"}, []byte(`{}`), now)
	expect("TMDB's name changed", "fabuleux")
	expect("TMDB's name changed", "amelie", "movie/tmdb/1")

	s.SetTitleEdit(ctx, "movie", "1", "name", "fr", "Le Fabuleux Destin d'Amélie Poulain", now)
	expect("an admin's name", "poulain", "movie/tmdb/1")
	s.DeleteTitleEdit(ctx, "movie", "1", "name", "fr")
	expect("an admin's name taken back", "poulain")

	put(CatalogItem{ID: id(0), Kind: "movie", Name: "file name", SortName: "f", TMDB: "1"},
		CatalogItem{ID: id(1), Kind: "series", Name: "Le Monde de Bougon", SortName: "b"},
		CatalogItem{ID: id(2), Kind: "movie", Name: "Up", SortName: "u", TMDB: "2"})
	expect("a file renamed", "monde", "item/"+id(1))
	if err := s.DeleteCatalog(ctx, []string{id(1)}); err != nil {
		t.Fatal(err)
	}
	expect("a file gone", "bougon")
}

// searchIndexOff counts the names the index has wrong: missing, left
// behind, or other than they are.
func searchIndexOff(t *testing.T, s *Store) int {
	t.Helper()
	sources := `SELECT * FROM (SELECT 't/' || kind || '/' || tmdb AS source, search_name AS name FROM catalog_titles WHERE search_name IS NOT NULL
		UNION ALL SELECT 'e/' || kind || '/' || tmdb || '/' || language, folded FROM title_edits WHERE field = 'name'
		UNION ALL SELECT 'i/' || id, lower(name) FROM catalog_items WHERE kind IN ('movie', 'series'))`
	indexed := `SELECT k.source, n.name FROM search_keys k JOIN search_names n ON n.rowid = k.rid`
	var off int
	if err := s.db.QueryRow(`SELECT
		(SELECT count(*) FROM (` + sources + ` EXCEPT ` + indexed + `))
		+ (SELECT count(*) FROM (` + indexed + ` EXCEPT ` + sources + `))
		+ (SELECT count(*) FROM search_keys) - (SELECT count(*) FROM search_names)`).Scan(&off); err != nil {
		t.Fatal(err)
	}
	return off
}
