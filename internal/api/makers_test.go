package api_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// A film's and a series' pages carry their facts from TMDB: who made them,
// their original name and language, dates, studios, networks, countries, a
// series' state and size, the IMDb ID and the trailer's link.
func TestTitleMakers(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	now := time.Now()
	lib := fmt.Sprintf("%032x", 0xf1)
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 1), Kind: "movie", Name: "Spirited Away", SortName: "spirited away", TMDB: "129", LibraryID: lib},
		{ID: fmt.Sprintf("%032x", 2), Kind: "series", Name: "Breaking Bad", SortName: "breaking bad", TMDB: "1396", LibraryID: lib},
	}, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "129", Name: "Spirited Away", Year: 2001}, []byte(`{
		"originalName":"千と千尋の神隠し","language":"ja","releaseDate":"2001-07-20",
		"crew":[{"tmdb":"608","name":"Hayao Miyazaki","character":"Director"},{"name":"Hayao Miyazaki","character":"Writer"}],
		"studios":["Studio Ghibli"],"countries":["JP"],"imdb":"tt0245429","trailer":"https://www.youtube.com/watch?v=ByXuk9QqQkk"}`), now)
	st.SetTitleDetails(ctx, store.Title{Kind: "series", TMDB: "1396", Name: "Breaking Bad", Year: 2008}, []byte(`{
		"releaseDate":"2008-01-20","lastAirDate":"2013-09-29","crew":[{"tmdb":"66633","name":"Vince Gilligan","character":"Creator"}],
		"networks":["AMC"],"countries":["US"],"status":"ended","seasonCount":5,"episodeCount":62}`), now)

	type crew struct{ ID, Name, Character string }
	type page struct {
		OriginalName, OriginalLanguage, ReleaseDate, LastAirDate, Status, IMDb, Trailer string
		Studios, Networks, Countries                                                    []string
		SeasonTotal, EpisodeTotal                                                       int
		Crew                                                                            []crew
	}
	var film page
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_129", &film); code != 200 {
		t.Fatalf("film: %d", code)
	}
	if film.OriginalName != "千と千尋の神隠し" || film.OriginalLanguage != "ja" || film.ReleaseDate != "2001-07-20" ||
		film.IMDb != "tt0245429" || film.Trailer != "https://www.youtube.com/watch?v=ByXuk9QqQkk" ||
		!slices.Equal(film.Studios, []string{"Studio Ghibli"}) || !slices.Equal(film.Countries, []string{"JP"}) {
		t.Errorf("film: %+v", film)
	}
	if len(film.Crew) != 2 || film.Crew[0] != (crew{"person_tmdb_608", "Hayao Miyazaki", "Director"}) || film.Crew[1].ID != "" {
		t.Errorf("film's crew: %+v", film.Crew)
	}
	var series page
	if code := get(t, srv, "/api/v1/titles/title_series_tmdb_1396", &series); code != 200 {
		t.Fatalf("series: %d", code)
	}
	if series.Status != "ended" || series.SeasonTotal != 5 || series.EpisodeTotal != 62 || series.LastAirDate != "2013-09-29" ||
		!slices.Equal(series.Networks, []string{"AMC"}) || len(series.Crew) != 1 || series.Crew[0].Character != "Creator" {
		t.Errorf("series: %+v", series)
	}
}
