package store

import (
	"context"
	"strings"
	"testing"
)

// A season moved from one of a show's folders to another (two series
// items, the same TMDB show): deleteCatalog doesn't record it as left (the
// same season stays in another of the series' items), so putCatalog
// shouldn't record it as arrived either (history gained an "arrived"
// for a season that never left).
func TestSeasonMovedDoesntArrive(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	count := func(event string) int {
		var c int
		s.db.QueryRowContext(ctx, `SELECT count(*) FROM title_history WHERE kind = 'season' AND event = ? AND season = 2`, event).Scan(&c)
		return c
	}
	seriesA := CatalogItem{ID: id(0), Kind: "series", Name: "Show", SortName: "show", TMDB: "5"}
	seriesB := CatalogItem{ID: id(1), Kind: "series", Name: "Show (2005)", SortName: "show 2005", TMDB: "5"}
	seasonA := CatalogItem{ID: id(2), Kind: "season", Name: "Season 2", SortName: "season 2", SeriesID: id(0), SeasonNumber: n(2)}
	if err := s.PutCatalog(ctx, []CatalogItem{seriesA, seriesB, seasonA}, 1); err != nil {
		t.Fatal(err)
	}
	// The season's folder moved into the other series folder: a new
	// season item there, the old one gone, written as one change.
	seasonB := CatalogItem{ID: id(3), Kind: "season", Name: "Season 2", SortName: "season 2", SeriesID: id(1), SeasonNumber: n(2)}
	if err := s.WriteIndex(ctx, IndexWrite{Items: []CatalogItem{seasonB}, Pass: 1, Gone: []string{id(2)}}); err != nil {
		t.Fatal(err)
	}
	if a, l := count("arrived"), count("left"); a != 1 || l != 0 {
		t.Fatalf("season 2 moved between the show's folders: arrived %d, left %d (want 1, 0)", a, l)
	}
}

// A file's item that held two episodes (S01E01-E02) and is indexed again
// as something else than an episode (a film, reclassified): the row of
// its second episode stayed, still an episode of the old series, pointing
// to an item now a film, and nothing removed it later (UnseenCatalog
// has no caller; deleteCatalog removes range rows only with their item).
func TestRangeRowsGoWithTheEpisode(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	series := CatalogItem{ID: id(0), Kind: "series", Name: "A", SortName: "a", TMDB: "1"}
	season := CatalogItem{ID: id(1), Kind: "season", Name: "S1", SortName: "s1", SeriesID: id(0), SeasonNumber: n(1)}
	file := CatalogItem{ID: id(2), Kind: "episode", Name: "E1", SortName: "e1", SeriesID: id(0), SeasonID: id(1),
		SeasonNumber: n(1), EpisodeNumber: n(1), EpisodeNumberEnd: n(2)}
	if err := s.PutCatalog(ctx, []CatalogItem{series, season, file}, 1); err != nil {
		t.Fatal(err)
	}
	film := CatalogItem{ID: id(2), Kind: "movie", Name: "F", SortName: "f", TMDB: "9"}
	if err := s.PutCatalog(ctx, []CatalogItem{film}, 1); err != nil {
		t.Fatal(err)
	}
	var left int
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM catalog_items WHERE range_of = ?`, id(2)).Scan(&left)
	eps, err := s.CatalogEpisodes(ctx, id(0))
	if err != nil {
		t.Fatal(err)
	}
	if left != 0 || eps[1] != 0 {
		t.Fatalf("item now a film: %d range rows left, series still counts %d episode(s) in season 1", left, eps[1])
	}
}
