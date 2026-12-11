package store

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// What the valuation reads: who counts, what they watched, marked and
// wished for, and the films and seasons the libraries have, with their
// lengths; a disabled account doesn't count.
func TestValuationFacts(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	gone, goneProf, _ := s.CreateAccount(ctx, "subject-2", owner("2"))
	if err := s.SetAccountDisabled(ctx, gone.ID, true); err != nil {
		t.Fatal(err)
	}
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "movie", Name: "Film", SortName: "film", TMDB: "7", RuntimeMs: 6_000_000, AddedAt: now},
		{ID: id(1), Kind: "series", Name: "Show", SortName: "show", TMDB: "8"},
		{ID: id(2), Kind: "episode", Name: "E1", SortName: "e1", SeriesID: id(1), SeasonNumber: n(1), EpisodeNumber: n(1), RuntimeMs: 1_200_000, AddedAt: now},
	}, 1)
	s.RefreshTitleKeys(ctx)
	s.RecordPlay(ctx, prof.ID, "movie/tmdb/7", id(0), 3_000_000, false, now)
	s.RecordPlay(ctx, goneProf.ID, "series/tmdb/8/s1/e1", id(2), 0, true, now)
	s.SetFavorite(ctx, prof.ID, "series/tmdb/8", id(1), true, now)
	if err := s.AddWish(ctx, prof.ID, "series/tmdb/8/s2"); err != nil {
		t.Fatal(err)
	}
	f, err := s.ValuationFacts(ctx, now, []ProfileTitle{{ProfileID: prof.ID, Title: "movie/tmdb/9"}}, 60)
	if err != nil {
		t.Fatal(err)
	}
	if !f.Profiles[prof.ID].Active || f.Profiles[goneProf.ID].Active {
		t.Errorf("profiles: %+v", f.Profiles)
	}
	film, s1, s2, wanted := f.Titles["movie/tmdb/7"], f.Titles["series/tmdb/8/s1"], f.Titles["series/tmdb/8/s2"], f.Titles["movie/tmdb/9"]
	if film == nil || !film.InLibrary || film.RuntimeMs != 6_000_000 || film.Name != "Film" {
		t.Errorf("the film: %+v", film)
	}
	if s1 == nil || !s1.InLibrary || s1.Season != 1 || s1.Episodes[1] != 1_200_000 || s1.Name != "Show" {
		t.Errorf("season 1: %+v", s1)
	}
	if film.Added.IsZero() || s1.Added.IsZero() {
		t.Errorf("arrival: the film %v, season 1 %v", film.Added, s1.Added)
	}
	if s2 == nil || s2.InLibrary {
		t.Errorf("season 2, wished for: %+v", s2)
	}
	if wanted == nil || wanted.InLibrary {
		t.Errorf("a film on a watchlist: %+v", wanted)
	}
	if len(f.Viewings) != 2 || len(f.Favorites) != 1 || len(f.Requests) != 1 || f.Requests[0].Title != "series/tmdb/8/s2" {
		t.Errorf("viewings %+v, favorites %+v, requests %+v", f.Viewings, f.Favorites, f.Requests)
	}
}

// The operator's weights are kept, and nil goes back to none.
func TestValuationWeights(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if w, err := s.ValuationWeights(ctx); w != nil || err != nil {
		t.Fatalf("never set: %v %v", w, err)
	}
	if err := s.SetValuationWeights(ctx, map[string]int{"rating": 3}); err != nil {
		t.Fatal(err)
	}
	if w, _ := s.ValuationWeights(ctx); w["rating"] != 3 {
		t.Errorf("set: %v", w)
	}
	if err := s.SetValuationWeights(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if w, _ := s.ValuationWeights(ctx); w != nil {
		t.Errorf("reset: %v", w)
	}
}

// Genres come with a title's page and go with the title; the valuation
// reads them, and the accounts' tastes only while the operator asks.
func TestValuationTastes(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	acct, _, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	id := strings.Repeat("0", 31) + "a"
	s.PutCatalog(ctx, []CatalogItem{{ID: id, Kind: "movie", Name: "Film", SortName: "film", TMDB: "7"}}, 1)
	s.RefreshTitleKeys(ctx)
	s.PutTitles(ctx, []Title{{Kind: "movie", TMDB: "7", Name: "Film"}}, now)
	if err := s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "7", Name: "Film", Genres: []TitleGenre{{18, "Drama"}}}, []byte(`{}`), now); err != nil {
		t.Fatal(err)
	}
	s.SetAccountTastes(ctx, acct.ID, Tastes{Prefer: "movies", Genres: []int{18}}, now)
	f, err := s.ValuationFacts(ctx, now, nil, 60)
	if err != nil {
		t.Fatal(err)
	}
	if g := f.Titles["movie/tmdb/7"].Genres; len(g) != 1 || g[0] != 18 {
		t.Errorf("genres: %v", g)
	}
	if len(f.Tastes) != 0 {
		t.Errorf("tastes read while not asked: %v", f.Tastes)
	}
	s.SetTastesAsked(ctx, true)
	if f, _ = s.ValuationFacts(ctx, now, nil, 60); f.Tastes[acct.ID].Prefer != "movies" {
		t.Errorf("tastes: %v", f.Tastes)
	}
	if g, _ := s.TasteGenres(ctx, "fr-CA"); len(g) != 1 || g[0].Name != "Drama" {
		t.Errorf("choices: %v", g)
	}
	// Named in another language once the title's texts in it come.
	s.SetTitleTexts(ctx, "fr-CA", Title{Kind: "movie", TMDB: "7", Name: "Film", Genres: []TitleGenre{{18, "Drame"}}}, []byte(`{"genres":["Drame"]}`), "", now)
	if g, _ := s.TasteGenres(ctx, "fr-CA"); len(g) != 1 || g[0].Name != "Drame" {
		t.Errorf("in French: %v", g)
	}
	// And from texts kept before genres were: a German text, then the
	// title's page fetched again.
	s.SetTitleTexts(ctx, "de-DE", Title{Kind: "movie", TMDB: "7", Name: "Film"}, []byte(`{"genres":["Drama (de)"]}`), "", now)
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "7", Name: "Film", Genres: []TitleGenre{{18, "Drama"}}}, []byte(`{}`), now)
	if g, _ := s.TasteGenres(ctx, "de-DE"); len(g) != 1 || g[0].Name != "Drama (de)" {
		t.Errorf("from earlier texts: %v", g)
	}
	// The title gone, its genres go too.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM catalog_titles`); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.TasteGenres(ctx, "fr-CA"); len(g) != 0 {
		t.Errorf("genres outlived their title: %v", g)
	}
}

// What TMDB and the libraries say of each valued title: its other IDs,
// name, rating and release (a season's first air date), its genres, and a
// season's aired episodes with their length; a film whose page hasn't come
// yet goes by its file's name.
func TestValuationFactsDescribed(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "movie", Name: "Heat (file)", SortName: "heat", TMDB: "949", IMDb: "tt0113277"},
		{ID: id(1), Kind: "movie", Name: "Pending (file)", SortName: "pending", TMDB: "13"},
		{ID: id(2), Kind: "series", Name: "Show", SortName: "show", TMDB: "8", TVDB: "121361"},
		{ID: id(3), Kind: "episode", Name: "E1", SortName: "e1", SeriesID: id(2), SeasonNumber: n(1), EpisodeNumber: n(1)},
	}, 1)
	s.RefreshTitleKeys(ctx)
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "949", Name: "Heat", ReleaseDate: "1995-12-15", Rating: 7.9, Votes: 7000,
		Popularity: 30, Genres: []TitleGenre{{80, "Crime"}, {18, "Drama"}}}, []byte(`{}`), now)
	s.SetTitleDetails(ctx, Title{Kind: "series", TMDB: "8", Name: "The Show", Rating: 8.5, Votes: 100,
		Genres: []TitleGenre{{18, "Drama"}}}, []byte(`{}`), now)
	s.SetSeason(ctx, "8", Season{Number: 1, AirDate: "2011-04-17", Episodes: []Episode{
		{Number: 1, AirDate: "2011-04-17", Runtime: 62}, {Number: 2, AirDate: "2011-04-24"}, {Number: 3, AirDate: "2027-01-01"},
	}}, now)

	f, err := s.ValuationFacts(ctx, now, nil, 60)
	if err != nil {
		t.Fatal(err)
	}
	heat, pending, season := f.Titles["movie/tmdb/949"], f.Titles["movie/tmdb/13"], f.Titles["series/tmdb/8/s1"]
	if heat == nil || heat.Name != "Heat" || heat.IMDb != "tt0113277" || heat.Rating != 7.9 || heat.Votes != 7000 ||
		heat.Popularity != 30 || heat.Released.Format(time.DateOnly) != "1995-12-15" || !slices.Equal(heat.Genres, []int{18, 80}) {
		t.Errorf("the film: %+v", heat)
	}
	if pending == nil || pending.Name != "Pending (file)" || pending.Rating != 0 {
		t.Errorf("a film without its page: %+v", pending)
	}
	if season == nil || season.Name != "The Show" || season.TVDB != "121361" || season.Rating != 8.5 ||
		season.Released.Format(time.DateOnly) != "2011-04-17" || !slices.Equal(season.Genres, []int{18}) {
		t.Errorf("the season: %+v", season)
	}
	if want := map[int]int64{1: 62 * 60_000, 2: 0}; season != nil && !maps.Equal(season.Episodes, want) {
		t.Errorf("the season's episodes: %v, want %v", season.Episodes, want)
	}
}

// A film's file replaced (a new item, a new date) keeps the film's first
// arrival: an upgrade doesn't make it look just added.
func TestValuationFilmSwapKeepsArrival(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	first := now.AddDate(0, -6, 0).Truncate(time.Second)
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	s.PutCatalog(ctx, []CatalogItem{{ID: id(0), Kind: "movie", Name: "Film", SortName: "film", TMDB: "7", AddedAt: first}}, 1)
	s.PutCatalog(ctx, []CatalogItem{{ID: id(1), Kind: "movie", Name: "Film", SortName: "film", TMDB: "7", AddedAt: now}}, 2)
	if err := s.DeleteCatalog(ctx, []string{id(0)}); err != nil {
		t.Fatal(err)
	}
	s.RefreshTitleKeys(ctx)
	f, err := s.ValuationFacts(ctx, now, nil, 60)
	if err != nil {
		t.Fatal(err)
	}
	if film := f.Titles["movie/tmdb/7"]; film == nil || !film.Added.Equal(first) {
		t.Fatalf("the film: %+v, want added %v", film, first)
	}
}

// A season wished for that arrived, then watched, no longer counts as a
// request, its episode kept by TMDB's ID as the library keys it.
func TestWishFactsEpisodeByID(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	now := time.Unix(10_000_000, 0)
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	// A season wished for arrived yesterday; the profile has since watched
	// its episode, kept (as the library keys it) by TMDB's episode ID.
	s.db.ExecContext(ctx, `INSERT INTO wish_arrivals (profile_id, title, arrived_at) VALUES (?, 'series/tmdb/7/s1', ?)`, prof.ID, now.Add(-24*time.Hour).Unix())
	s.db.ExecContext(ctx, `INSERT INTO own_episodes (series, season, episode, tmdb_id) VALUES ('7', 1, 1, 700)`)
	s.db.ExecContext(ctx, `INSERT INTO profile_titles (profile_id, title, played, play_count, last_played_at, updated_at) VALUES (?, 'series/tmdb/7/e700', 1, 1, ?, ?)`,
		prof.ID, now.Unix(), now.Unix())
	f, err := s.ValuationFacts(ctx, now, nil, 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range f.Requests {
		if r.Title == "series/tmdb/7/s1" {
			t.Fatalf("a season the profile watched since it arrived still counts as a request: %+v", f.Requests)
		}
	}
}

// A series watchlisted with no season here or seen counts for each of its
// aired seasons: not its specials, nor one to come.
func TestValuationSeriesWithoutSeasons(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	for _, se := range []Season{{Number: 0, Name: "Specials", AirDate: "2019-01-01"}, {Number: 1, Name: "S1", AirDate: "2020-01-01"},
		{Number: 2, Name: "S2", AirDate: "2021-01-01"}, {Number: 3, Name: "S3", AirDate: "2027-01-01"}} {
		if err := s.SetSeason(ctx, "9", se, now); err != nil {
			t.Fatal(err)
		}
	}
	f, err := s.ValuationFacts(ctx, now, []ProfileTitle{{ProfileID: prof.ID, Title: "series/tmdb/9"}}, 30)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for k := range f.Titles {
		got = append(got, k)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"series/tmdb/9/s1", "series/tmdb/9/s2"}) {
		t.Errorf("valued: %v", got)
	}
}
