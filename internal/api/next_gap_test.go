package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// Library-only: the library has S1E1, S1E12 and S2E1; TMDB lists S1E1-E12,
// all aired. E2-E11 (ten episodes) are hidden. After S1E1 the next one the
// profile may see is S1E12, not S2E1: nextEpisode took only the first 10
// of the season's following episodes and never looked past them.
func TestNextEpisodePastTenHidden(t *testing.T) {
	p := playedServer(t, options{})
	srv, st := p.srv, p.st
	ctx := context.Background()
	now := time.Now()
	n := func(i int) *int { return &i }
	id := func(i int) string { return fmt.Sprintf("%032x", i) }
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(0x20), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399"},
		{ID: id(1), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0x20), SeasonNumber: n(1), EpisodeNumber: n(1)},
		{ID: id(0x21), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0x20), SeasonNumber: n(1), EpisodeNumber: n(12)},
		{ID: id(0x22), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0x20), SeasonNumber: n(2), EpisodeNumber: n(1)},
	}, 1)
	st.RefreshTitleKeys(ctx)
	det, _ := json.Marshal(store.TitleDetails{Seasons: []store.SeasonInfo{{Number: 1, EpisodeCount: 12}, {Number: 2, EpisodeCount: 1}}})
	st.SetTitleDetails(ctx, store.Title{Kind: "series", TMDB: "1399", Name: "GoT"}, det, now)
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "series", TMDB: "1399"}, nil, "2011-04-17", "2011-04-17", now)
	var eps []store.Episode
	for i := 1; i <= 12; i++ {
		eps = append(eps, store.Episode{Number: i, AirDate: "2011-04-17"})
	}
	st.SetSeason(ctx, "1399", store.Season{Number: 1, Episodes: eps}, now)
	st.SetSeason(ctx, "1399", store.Season{Number: 2, Episodes: []store.Episode{{Number: 1, AirDate: "2012-04-01"}}}, now)
	st.SetTitlesShown(ctx, "library")
	code, body := post(t, srv, "/api/v1/playback", `{"titleId":"title_series_tmdb_1399_s1_e1"}`)
	if code != 201 {
		t.Fatalf("play: %d %s", code, body)
	}
	var pb struct{ Next *struct{ ID string } }
	json.Unmarshal([]byte(body), &pb)
	got := ""
	if pb.Next != nil {
		got = pb.Next.ID
	}
	if got != "title_series_tmdb_1399_s1_e12" {
		t.Errorf("library-only, after S1E1 (E2-E11 hidden): next %q, want S1E12", got)
	}
}
