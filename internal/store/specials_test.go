package store

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"
)

// A specials file goes to the TMDB specials its name gives, in the order it
// gives them, one per episode it holds; as its numbers say when they name
// its specials, or when it names none or not as many.
func TestSpecialKeys(t *testing.T) {
	specials := []tmdbSpecial{
		{id: 101, number: 1, names: []string{"Behind the Walls"}},
		{id: 102, number: 2, names: []string{"The Making of Prison Break"}},
		{id: 103, number: 3, names: []string{"If These Walls could Speak"}},
		{id: 108, number: 8, names: []string{"Le Boulet", "The Old Ball and Chain"}},
		{id: 109, number: 9, names: []string{"Libre", "Free"}},
		{id: 110, number: 10, names: []string{"The Road to Freedom"}},
	}
	two := []specialRow{{id: "a", number: 1}, {id: "a-2", number: 2}}
	for _, c := range []struct {
		name string
		rows []specialRow
		want map[string]string
	}{
		{"Prison Break - S00E01-E02 - The Old Ball and Chain (1) + Free (2) WEBRip-1080p.mkv", two,
			map[string]string{"a": "series/tmdb/2288/e108", "a-2": "series/tmdb/2288/e109"}},
		// Named the other way round: in its name's order.
		{"Prison Break - S00E01-E02 - Free + The Old Ball and Chain.mkv", two,
			map[string]string{"a": "series/tmdb/2288/e109", "a-2": "series/tmdb/2288/e108"}},
		// One title for two episodes: as its numbers say.
		{"Prison Break - S00E01-E02 - The Final Break.mkv", two, nil},
		// Its numbers' title in it: as they say.
		{"Prison Break - S00E03 - If These Walls could Speak.mkv", []specialRow{{id: "b", number: 3}}, nil},
		{"Prison Break - S00E03 - The Road to Freedom.mkv", []specialRow{{id: "c", number: 3}}, map[string]string{"c": "series/tmdb/2288/e110"}},
		// "Free" isn't in "Freedom": one title for one episode, as said.
		{"Prison Break - S00E05 - Le Boulet.mkv", []specialRow{{id: "d", number: 5}}, map[string]string{"d": "series/tmdb/2288/e108"}},
		{"Prison Break - S00E05 - Something Else.mkv", []specialRow{{id: "e", number: 5}}, nil},
	} {
		got := specialKeys(&specialFile{series: "2288", name: c.name, rows: c.rows}, specials)
		if !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Through the catalog: a specials file of two episodes named for TMDB's
// eighth and ninth specials takes their keys, its range row too, and keeps
// them when the specials season is kept again; another, named for its own
// numbers, stays.
func TestSpecialsByTitleKeys(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	specials := Season{Number: 0, Name: "Specials"}
	for i, name := range []string{"Behind the Walls", "The Making of", "If These Walls could Speak"} {
		specials.Episodes = append(specials.Episodes, Episode{ID: 101 + i, Number: i + 1, Name: name})
	}
	specials.Episodes = append(specials.Episodes,
		Episode{ID: 108, Number: 8, Name: "Le Boulet", NameEn: "The Old Ball and Chain"},
		Episode{ID: 109, Number: 9, Name: "Libre", NameEn: "Free"})
	if err := s.SetSeason(ctx, "2288", specials, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "series", Name: "S", SortName: "s", TMDB: "2288"},
		{ID: id(1), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0), SeasonNumber: n(0), EpisodeNumber: n(1), EpisodeNumberEnd: n(2),
			FileName: "Prison Break - S00E01-E02 - The Old Ball and Chain (1) + Free (2) WEBRip-1080p.mkv"},
		{ID: id(2), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0), SeasonNumber: n(0), EpisodeNumber: n(3),
			FileName: "Prison Break - S00E03 - If These Walls could Speak.mkv"},
	}, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		if got := keyOfItem(t, s, id(1)); got != "series/tmdb/2288/e108" {
			t.Errorf("%s, the file: %s", when, got)
		}
		if got := keyOfItem(t, s, rangeID(id(1), 2)); got != "series/tmdb/2288/e109" {
			t.Errorf("%s, its second episode: %s", when, got)
		}
		if got := keyOfItem(t, s, id(2)); got != "series/tmdb/2288/e103" {
			t.Errorf("%s, a file named for its numbers: %s", when, got)
		}
	}
	check("indexed")
	if err := s.SetSeason(ctx, "2288", specials, time.Now()); err != nil {
		t.Fatal(err)
	}
	check("its season kept again")

	// An order is chosen whose seasons have no specials: the file stays
	// TMDB's eighth and ninth specials, told by TMDB's own names.
	shown := Season{Number: 1, Name: "Season 1", Arranged: true, Episodes: []Episode{{ID: 201, Number: 1, Name: "Pilot"}}}
	if err := s.ArrangeSeries(ctx, "2288", "group1", "An order", []Season{shown}, []Season{specials}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	check("an order chosen without specials")
	// TMDB's own specials' names go with the seasons when old.
	if err := s.PurgeSeasons(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var left int
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM own_specials`).Scan(&left)
	if left != 0 {
		t.Errorf("own specials' names kept past the seasons: %d", left)
	}
}
