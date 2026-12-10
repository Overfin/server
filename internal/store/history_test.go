package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Upgrading, what the libraries have arrived at the date it was added:
// films and seasons (a season with its series' IDs), not series or
// episodes.
func TestHistoryStartsWithTheLibrary(t *testing.T) {
	s := openAt(t, 69)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	added := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
	for _, row := range []struct {
		id, kind, series, tmdb, tvdb string
		season                       any
	}{
		{id(0), "movie", "", "1", "", nil},
		{id(1), "series", "", "3", "33", nil},
		{id(2), "season", id(1), "", "", 2},
		{id(3), "episode", id(1), "", "", 2},
	} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO catalog_items (id, kind, name, sort_name, rating, seen, tmdb, tvdb, series_id, season_number, added_at)
			VALUES (?, ?, 'x', 'x', '', 1, nullif(?, ''), nullif(?, ''), nullif(?, ''), ?, ?)`, row.id, row.kind, row.tmdb, row.tvdb, row.series, row.season, added.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := s.TitleHistory(ctx, time.Time{}, "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events: %+v", events)
	}
	film, season := events[0], events[1]
	if film.Event != "arrived" || film.Kind != "movie" || film.TMDB != "1" || !film.At.Equal(added) {
		t.Errorf("film: %+v", film)
	}
	if season.Kind != "season" || season.TMDB != "3" || season.TVDB != "33" || season.Season == nil || *season.Season != 2 {
		t.Errorf("season: %+v", season)
	}
}

// A title not in the libraries fits the categories TMDB can tell: an
// animated Japanese film is in Films and Anime, not Series; a category on
// a library fits none of these; nothing known, only rules on kind fit.
func TestTitleCategories(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "1", Name: "Anime film", Genres: []TitleGenre{{ID: 16, Name: "Animation"}}}, []byte(`{"language":"ja"}`), now)
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "2", Name: "Drama", Genres: []TitleGenre{{ID: 18, Name: "Drama"}}}, []byte(`{"language":"fr"}`), now)
	save := func(name string, rules CategoryRules) string {
		t.Helper()
		c := &Category{Names: map[string]string{"en": name}, Rules: rules}
		if err := s.SaveCategory(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	films := save("Films", CategoryRules{Kinds: []string{"movie"}})
	save("Series", CategoryRules{Kinds: []string{"series"}})
	anime := save("Anime", CategoryRules{Genres: []int{16}, Languages: []string{"ja"}})
	lib4k := save("Library A", CategoryRules{Libraries: []string{strings.Repeat("a", 32)}})
	// A category leaving out one with a library rule still fits titles no
	// library has yet (the library rule can't tell, so it leaves nothing out).
	films2 := save("Films but not 4K", CategoryRules{Kinds: []string{"movie"}, Except: []string{lib4k}})
	got, err := s.TitleCategories(ctx, []string{"movie/1", "movie/2", "movie/3", "movie/1"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"movie/1": {films, anime, films2}, "movie/2": {films, films2}, "movie/3": {films, films2}}
	for key, ids := range want {
		if strings.Join(got[key], ",") != strings.Join(ids, ",") {
			t.Errorf("%s: %v, want %v", key, got[key], ids)
		}
	}
}

// A film's file replaced (a new item for the same film), or a second copy
// coming and going: the film neither arrives nor leaves again.
func TestHistoryFilmCopies(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	film := func(n int) CatalogItem {
		return CatalogItem{ID: id(n), Kind: "movie", Name: "F", SortName: "f", TMDB: "77"}
	}
	count := func(event string) int {
		var n int
		s.db.QueryRowContext(ctx, `SELECT count(*) FROM title_history WHERE event = ? AND tmdb = '77'`, event).Scan(&n)
		return n
	}
	if err := s.PutCatalog(ctx, []CatalogItem{film(0)}, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.PutCatalog(ctx, []CatalogItem{film(1)}, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCatalog(ctx, []string{id(0)}); err != nil {
		t.Fatal(err)
	}
	if a, l := count("arrived"), count("left"); a != 1 || l != 0 {
		t.Fatalf("after the swap: arrived %d, left %d", a, l)
	}
	if err := s.DeleteCatalog(ctx, []string{id(1)}); err != nil {
		t.Fatal(err)
	}
	if l := count("left"); l != 1 {
		t.Fatalf("last copy gone: left %d", l)
	}
}

// A favorite never played, merged with a copied history's favorite that
// has no date either, stays undated: it isn't a line of History.
func TestHistoryUndatedMerge(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err := s.SetFavorite(ctx, prof.ID, "movie/tmdb/5", "", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.MergePersonal(ctx, prof.ID, []Personal{{Title: "movie/tmdb/5", Favorite: true}}); err != nil {
		t.Fatal(err)
	}
	var last any
	if err := s.db.QueryRowContext(ctx, `SELECT last_played_at FROM profile_titles WHERE profile_id = ? AND title = 'movie/tmdb/5'`,
		prof.ID).Scan(&last); err != nil || last != nil {
		t.Errorf("last played: %v %v, want NULL", last, err)
	}
	// One written as 0 before isn't listed either.
	if _, err := s.db.ExecContext(ctx, `UPDATE profile_titles SET last_played_at = 0 WHERE profile_id = ?`, prof.ID); err != nil {
		t.Fatal(err)
	}
	if titles, err := s.History(ctx, prof.ID, 0, 10); err != nil || len(titles) != 0 {
		t.Errorf("history: %v %v, want none", titles, err)
	}
}
