package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// gotSeries puts a series in a library: season 1 with one of its two
// episodes, season 2 with none.
func gotSeries(t *testing.T, st *store.Store, library string) {
	t.Helper()
	ctx := context.Background()
	det, _ := json.Marshal(store.TitleDetails{Seasons: []store.SeasonInfo{{Number: 1, EpisodeCount: 2, AirDate: "2011-04-17"}, {Number: 2, EpisodeCount: 1, AirDate: "2012-04-01"}}})
	st.SetTitleDetails(ctx, store.Title{Kind: "series", TMDB: "1399", Name: "GoT"}, det, time.Now())
	st.SetSeason(ctx, "1399", store.Season{Number: 1, Name: "Season 1", AirDate: "2011-04-17", Episodes: []store.Episode{{Number: 1, AirDate: "2011-04-17"}, {Number: 2, AirDate: "2011-04-24"}}}, time.Now())
	st.SetSeason(ctx, "1399", store.Season{Number: 2, Name: "Season 2", AirDate: "2012-04-01", Episodes: []store.Episode{{Number: 1, AirDate: "2012-04-01"}}}, time.Now())
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "series", TMDB: "1399"}, nil, "2011-04-17", "2011-04-17", time.Now())
	n := func(i int) *int { return &i }
	series, season := fmt.Sprintf("%032x", 2), fmt.Sprintf("%032x", 3)
	if err := st.PutCatalog(ctx, []store.CatalogItem{
		{ID: series, Kind: "series", Name: "GoT", SortName: "t", TMDB: "1399", LibraryID: library},
		{ID: season, Kind: "season", Name: "Season 1", SortName: "s", SeriesID: series, SeasonNumber: n(1), LibraryID: library},
		{ID: fmt.Sprintf("%032x", 4), Kind: "episode", Name: "E1", SortName: "e", SeriesID: series, SeasonID: season, SeasonNumber: n(1), EpisodeNumber: n(1), LibraryID: library},
	}, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
}

// The library's titles only: nothing can be wished for, as /me says.
func TestNoWishesUnderLibraryOnly(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st, wishes: true})
	gotSeries(t, st, "")
	if err := st.SetTitlesShown(context.Background(), "library"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"title_series_tmdb_1399", "title_series_tmdb_1399_s1"} {
		if code, body := put(t, srv, "PUT", "/api/v1/me/wishlist/"+id, ""); code != 403 || !strings.Contains(body, "wishes-off") {
			t.Errorf("%s: %d %s", id, code, body)
		}
	}
	if all, _ := st.AllWishes(context.Background()); len(all) != 0 {
		t.Errorf("stored: %+v", all)
	}
}

// A series wished for by a profile limited to a library: only the seasons
// it may see, not one no library has.
func TestSeriesWishSkipsHiddenSeasons(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st, wishes: true})
	films := fmt.Sprintf("%032x", 0xf1)
	gotSeries(t, st, films)
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	if code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":["lib_`+films+`"]}`); code != 200 {
		t.Fatalf("limit: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}
	if code, _ := put(t, srv, "PUT", "/api/v1/me/wishlist/title_series_tmdb_1399_s2", ""); code != 404 {
		t.Errorf("season 2 asked for: %d", code)
	}
	if code, body := put(t, srv, "PUT", "/api/v1/me/wishlist/title_series_tmdb_1399", ""); code != 204 {
		t.Fatalf("series: %d %s", code, body)
	}
	all, err := st.AllWishes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, w := range all {
		keys = append(keys, w.Title)
	}
	if strings.Join(keys, " ") != "series/tmdb/1399/s1" {
		t.Errorf("stored: %v", keys)
	}
}
