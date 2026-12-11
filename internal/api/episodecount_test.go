package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// A profile limited to some libraries sees, of a series, the episodes
// those libraries have: its count and availability say nothing of another
// library's (rules 42, 43).
func TestEpisodeCountOfALimitedProfile(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	n := func(i int) *int { return &i }
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "series", Name: "X", SortName: "x", TMDB: "1399", LibraryID: "jeunesse"},
		{ID: id(2), Kind: "episode", Name: "E1", SortName: "e", SeriesID: id(1), SeasonNumber: n(1), EpisodeNumber: n(1), LibraryID: "jeunesse"},
		{ID: id(3), Kind: "series", Name: "X", SortName: "x", TMDB: "1399", LibraryID: "series"},
		{ID: id(4), Kind: "episode", Name: "E2", SortName: "e", SeriesID: id(3), SeasonNumber: n(1), EpisodeNumber: n(2), LibraryID: "series"},
	}, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	now := time.Now()
	det, _ := json.Marshal(store.TitleDetails{Seasons: []store.SeasonInfo{{Number: 1, EpisodeCount: 2}}})
	st.SetTitleDetails(ctx, store.Title{Kind: "series", TMDB: "1399", Name: "X"}, det, now)
	st.SetSeason(ctx, "1399", store.Season{Number: 1, Name: "Saison 1", Episodes: []store.Episode{
		{Number: 1, AirDate: "2011-04-17"}, {Number: 2, AirDate: "2011-04-24"}}}, now)
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "series", TMDB: "1399"}, nil, "2011-04-17", "2011-04-17", now)
	count := func() (int, string) {
		t.Helper()
		var series testTitle
		if code := get(t, srv, "/api/v1/titles/title_series_tmdb_1399", &series); code != 200 || series.EpisodeCount == nil {
			t.Fatalf("series: %d %+v", code, series)
		}
		return series.EpisodeCount.InLibrary, series.Availability
	}
	if got, av := count(); got != 2 || av != "available" {
		t.Fatalf("every library: %d %s", got, av)
	}
	acct, err := st.AccountBySubject(ctx, subject)
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := st.Profiles(ctx, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileLimits(ctx, acct.ID, profiles[0].ID, store.ProfileLimits{SetLibraries: true, Libraries: []string{"jeunesse"}, SetTags: true, BlockedTags: nil}); err != nil {
		t.Fatal(err)
	}
	if got, av := count(); got != 1 || av != "partiallyAvailable" {
		t.Errorf("limited to one library: %d %s", got, av)
	}
}
