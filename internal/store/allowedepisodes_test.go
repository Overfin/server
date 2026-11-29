package store

import (
	"context"
	"strings"
	"testing"
)

// A profile limited to some libraries has of a series only the episodes
// those libraries have: the others' don't count, nor paired servers'.
func TestAllowedEpisodes(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "series", Name: "X", SortName: "x", TMDB: "1399", LibraryID: "jeunesse"},
		{ID: id(1), Kind: "episode", Name: "E1", SortName: "e", SeriesID: id(0), SeasonNumber: n(1), EpisodeNumber: n(1), LibraryID: "jeunesse"},
		{ID: id(2), Kind: "series", Name: "X", SortName: "x", TMDB: "1399", LibraryID: "series"},
		{ID: id(3), Kind: "episode", Name: "E1", SortName: "e", SeriesID: id(2), SeasonNumber: n(2), EpisodeNumber: n(1), LibraryID: "series"},
		{ID: id(4), Kind: "episode", Name: "E2", SortName: "e", SeriesID: id(2), SeasonNumber: n(2), EpisodeNumber: n(2), LibraryID: "series"},
		{ID: id(5), Kind: "episode", Name: "Special", SortName: "e", SeriesID: id(0), SeasonNumber: n(0), EpisodeNumber: n(1), LibraryID: "jeunesse"},
	}, 1)
	s.RefreshTitleKeys(ctx)
	series := TitleRef{Kind: "series", Source: "tmdb", ID: "1399"}
	s1 := TitleRef{Kind: "season", Source: "tmdb", ID: "1399", Season: 1}
	s2 := TitleRef{Kind: "season", Source: "tmdb", ID: "1399", Season: 2}
	s0 := TitleRef{Kind: "season", Source: "tmdb", ID: "1399", Season: 0}
	all, err := s.TitleInfos(ctx, []string{series.Key()}, "2026-11-29", "")
	if err != nil || all[series.Key()].Have != 3 {
		t.Fatalf("every library's: %+v %v", all[series.Key()], err)
	}
	got, err := s.AllowedEpisodes(ctx, Access{Libraries: []string{"jeunesse"}}, []TitleRef{series, s1, s2, s0, {Kind: "movie", Source: "tmdb", ID: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int{series.Key(): 1, s1.Key(): 1, s2.Key(): 0, s0.Key(): 1} {
		if got[key] != want {
			t.Errorf("%s: %d, want %d", key, got[key], want)
		}
	}
	if _, ok := got["movie/tmdb/1"]; ok {
		t.Error("a film counted")
	}
	if got, _ := s.AllowedEpisodes(ctx, Access{Libraries: []string{}}, []TitleRef{series}); got[series.Key()] != 0 {
		t.Errorf("no library: %v", got)
	}
}
