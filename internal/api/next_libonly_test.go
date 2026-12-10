package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// Library-only: the library has S1E2 and S2E1; TMDB lists S1E3 (aired, not
// in the library, so hidden). After S1E2 the next playable one is S2E1.
func TestNextEpisodeLibraryOnly(t *testing.T) {
	p := playedServer(t, options{})
	srv, st := p.srv, p.st
	ctx := context.Background()
	now := time.Now()
	n := func(i int) *int { return &i }
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 2), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399"},
		{ID: fmt.Sprintf("%032x", 1), Kind: "episode", Name: "E", SortName: "e", SeriesID: fmt.Sprintf("%032x", 2), SeasonNumber: n(1), EpisodeNumber: n(2)},
		{ID: fmt.Sprintf("%032x", 3), Kind: "episode", Name: "E", SortName: "e", SeriesID: fmt.Sprintf("%032x", 2), SeasonNumber: n(2), EpisodeNumber: n(1)},
	}, 1)
	st.RefreshTitleKeys(ctx)
	det, _ := json.Marshal(store.TitleDetails{Seasons: []store.SeasonInfo{{Number: 1, EpisodeCount: 3}, {Number: 2, EpisodeCount: 1}}})
	st.SetTitleDetails(ctx, store.Title{Kind: "series", TMDB: "1399", Name: "GoT"}, det, now)
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "series", TMDB: "1399"}, nil, "2011-04-17", "2011-04-17", now)
	st.SetSeason(ctx, "1399", store.Season{Number: 1, Episodes: []store.Episode{
		{Number: 1, AirDate: "2011-04-17"}, {Number: 2, AirDate: "2011-04-24"}, {Number: 3, AirDate: "2011-05-01"}}}, now)
	st.SetSeason(ctx, "1399", store.Season{Number: 2, Episodes: []store.Episode{{Number: 1, AirDate: "2012-04-01"}}}, now)
	st.SetTitlesShown(ctx, "library")
	code, body := post(t, srv, "/api/v1/playback", `{"titleId":"title_series_tmdb_1399_s1_e2"}`)
	var pb struct{ Next *struct{ ID string } }
	json.Unmarshal([]byte(body), &pb)
	if code != 201 {
		t.Fatalf("play: %d %s", code, body)
	}
	got := ""
	if pb.Next != nil {
		got = pb.Next.ID
	}

	if got != "title_series_tmdb_1399_s2_e1" {
		t.Errorf("library-only, after S1E2: next %q, want S2E1", got)
	}
	if code, b := put(t, srv, "PUT", "/api/v1/titles/title_series_tmdb_1399_s1_e2/played", ""); code != 200 {
		t.Fatalf("mark: %d %s", code, b)
	}
	var cw struct{ Items []struct{ ID string } }
	get(t, srv, "/api/v1/titles/continue", &cw)

	if len(cw.Items) == 0 {
		t.Errorf("library-only: Continue Watching drops the series after S1E2 though S2E1 is in the library")
	}
}
