package store

import (
	"context"
	"testing"
	"time"
)

// An order listing an episode twice: up next after it is the episode after
// the listing the profile came to, watching in order (the one whose
// episode before it was played last), else after its first.
func TestUpNextListedTwice(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ep := func(id, n int) Episode { return Episode{ID: id, Number: n, Name: "E", AirDate: "2020-01-01"} }
	for _, se := range []Season{
		{Number: 1, Name: "S1", Arranged: true, Episodes: []Episode{ep(11, 1), ep(12, 2), ep(13, 3)}},
		{Number: 2, Name: "S2", Arranged: true, Episodes: []Episode{ep(14, 1), ep(12, 2), ep(15, 3)}},
	} {
		if err := s.SetSeason(ctx, "7", se, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	_, prof, err := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err != nil {
		t.Fatal(err)
	}
	played := func(key string, at time.Time) {
		t.Helper()
		if err := s.SetPlayed(ctx, prof.ID, map[string]string{key: ""}, true, at); err != nil {
			t.Fatal(err)
		}
	}
	next := func() string {
		t.Helper()
		k, err := s.NextEpisodeAfter(ctx, prof.ID, "series/tmdb/7/e12", "2026-12-11")
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	start := time.Now().Add(-time.Hour)
	played("series/tmdb/7/e11", start)
	played("series/tmdb/7/e12", start.Add(time.Minute))
	if got := next(); got != "series/tmdb/7/s1/e3" {
		t.Errorf("after its first listing: %s", got)
	}
	// The third skipped: after the second listing, not back to it.
	played("series/tmdb/7/e14", start.Add(3*time.Minute))
	played("series/tmdb/7/e12", start.Add(4*time.Minute))
	if got := next(); got != "series/tmdb/7/s2/e3" {
		t.Errorf("after its second listing: %s", got)
	}
	r, err := s.PlaceWatched(ctx, prof.ID, TitleRef{Kind: "episode", Source: "tmdb", ID: "7", EpisodeID: 12})
	if err != nil || r.Season != 2 || r.Episode != 2 {
		t.Errorf("placed at %+v, %v", r, err)
	}
}
