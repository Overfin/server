package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// A chosen order that leaves out an episode a file is (own S1E2, ID 102;
// chosen S1 = 201, 101): the file is listed at the end of the chosen
// season 1, marking the season watched marks it, and Next Up offers it
// after the season's others. It goes when the order is dropped.
func TestLeftOutEpisodeListed(t *testing.T) {
	s, prof, id := episodeKeysFixture(t)
	ctx := context.Background()
	now := time.Now()
	own := []Season{season(1, 101, 102), season(2, 201)}
	for _, se := range own {
		if err := s.SetSeason(ctx, "7", se, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PutTitles(ctx, []Title{{Kind: "series", TMDB: "7", Name: "S"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ArrangeSeries(ctx, "7", "abc", "Absolute", []Season{season(1, 201, 101)}, own, now); err != nil {
		t.Fatal(err)
	}
	season1 := TitleRef{Kind: "season", Source: "tmdb", ID: "7", Season: 1}
	ns, err := s.SeasonEpisodes(ctx, season1, false)
	if err != nil || !slices.Equal(ns, []int{1, 2, 3}) {
		t.Fatalf("season 1: %v %v", ns, err)
	}
	var keys []string
	for _, n := range ns {
		keys = append(keys, TitleRef{Kind: "episode", Source: "tmdb", ID: "7", Season: 1, Episode: n}.Key())
	}
	infos, err := s.TitleInfos(ctx, keys, "2030-01-01", "")
	if err != nil {
		t.Fatal(err)
	}
	if e := infos[keys[2]]; e.Ref.Key() != "series/tmdb/7/e102" || !slices.Contains(e.Items, id(2)) {
		t.Fatalf("the left-out file at S1E3: %+v", e)
	}
	// Its key by ID is placed there too (what the site's "next" starts
	// from), not at season 0.
	if r, err := s.PlaceTitle(ctx, TitleRef{Kind: "episode", Source: "tmdb", ID: "7", EpisodeID: 102}); err != nil || r.Season != 1 || r.Episode != 3 {
		t.Errorf("placed: %+v %v", r, err)
	}
	// Season 1's first two watched: Next Up is the left-out one.
	marked := map[string]string{}
	for _, k := range keys[:2] {
		marked[infos[k].Ref.Key()] = ""
	}
	s.SetPlayed(ctx, prof.ID, marked, true, now)
	if next, err := s.NextEpisodeAfter(ctx, prof.ID, infos[keys[1]].Ref.Key(), "2030-01-01"); err != nil || next != keys[2] {
		t.Errorf("next: %q %v", next, err)
	}
	// Marking the season marks it.
	marked[infos[keys[2]].Ref.Key()] = ""
	s.SetPlayed(ctx, prof.ID, marked, true, now)
	if st := personal(t, s, prof.ID, "series/tmdb/7/e102"); !st.Played {
		t.Errorf("not marked with its season: %+v", st)
	}

	// The order dropped: TMDB's own, nothing added.
	if err := s.ArrangeSeries(ctx, "7", "", "", own, own, now); err != nil {
		t.Fatal(err)
	}
	if ns, _ := s.SeasonEpisodes(ctx, season1, false); !slices.Equal(ns, []int{1, 2}) {
		t.Errorf("own order: %v", ns)
	}
}

// A chosen order that leaves out an episode with no season of its own to
// go in (own S2E1, ID 201; the order has season 1 only): watched last, it's
// placed at its file's numbers, as its shown numbers fall back, so
// Continue Watching goes on after it, not back to it.
func TestLeftOutWithoutSeasonWatched(t *testing.T) {
	s, prof, _ := episodeKeysFixture(t)
	ctx := context.Background()
	now := time.Now()
	own := []Season{season(1, 101, 102), season(2, 201)}
	for _, se := range own {
		if err := s.SetSeason(ctx, "7", se, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PutTitles(ctx, []Title{{Kind: "series", TMDB: "7", Name: "S"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ArrangeSeries(ctx, "7", "abc", "Absolute", []Season{season(1, 102, 101)}, own, now); err != nil {
		t.Fatal(err)
	}
	s.SetPlayed(ctx, prof.ID, map[string]string{"series/tmdb/7/e101": "", "series/tmdb/7/e102": ""}, true, now.Add(-time.Hour))
	s.SetPlayed(ctx, prof.ID, map[string]string{"series/tmdb/7/e201": ""}, true, now)
	r, err := s.PlaceWatched(ctx, prof.ID, TitleRef{Kind: "episode", Source: "tmdb", ID: "7", EpisodeID: 201})
	if err != nil || r.Season != 2 || r.Episode != 1 {
		t.Errorf("placed: %+v %v", r, err)
	}
	keys, err := s.ContinueTitles(ctx, prof.ID, "2030-01-01", 10)
	if err != nil || !slices.Equal(keys, []string{"series/tmdb/7/s9/e1"}) {
		t.Errorf("continue watching: %v %v", keys, err)
	}
}
