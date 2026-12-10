package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// After a special watched mid-series, Play goes on as Continue Watching
// does: the next special, else the next episode not watched; never back
// to the first, watched already.
func TestUpNextAfterSpecial(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	ep := func(i, season, e int) CatalogItem {
		return CatalogItem{ID: id(i), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0), SeasonNumber: n(season), EpisodeNumber: n(e)}
	}
	if err := s.PutCatalog(ctx, []CatalogItem{{ID: id(0), Kind: "series", Name: "S", SortName: "s", TMDB: "1"},
		ep(1, 0, 1), ep(2, 0, 2), ep(3, 1, 1), ep(4, 1, 2), ep(5, 1, 3)}, 1); err != nil {
		t.Fatal(err)
	}
	s.RefreshTitleKeys(ctx)
	series := TitleRef{Kind: "series", Source: "tmdb", ID: "1"}
	now := time.Now()
	s.RecordPlay(ctx, prof.ID, "series/tmdb/1/s1/e1", id(3), 0, true, now.Add(-3*time.Hour))
	s.RecordPlay(ctx, prof.ID, "series/tmdb/1/s1/e2", id(4), 0, true, now.Add(-2*time.Hour))
	s.RecordPlay(ctx, prof.ID, "series/tmdb/1/s0/e1", id(1), 0, true, now.Add(-time.Hour))
	if key, _, err := s.SeriesUpNext(ctx, prof.ID, series, nil); err != nil || key != "series/tmdb/1/s0/e2" {
		t.Errorf("after S0E1: %q, %v; want the next special", key, err)
	}
	// The last special watched too: the next episode not watched.
	s.RecordPlay(ctx, prof.ID, "series/tmdb/1/s0/e2", id(2), 0, true, now)
	if key, _, err := s.SeriesUpNext(ctx, prof.ID, series, nil); err != nil || key != "series/tmdb/1/s1/e3" {
		t.Errorf("after S0E2: %q, %v; want S1E3", key, err)
	}
}
