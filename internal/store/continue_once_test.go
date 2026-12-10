package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// "A series shows once: an episode in the middle stands for it." Two
// episodes of one series left in the middle gave two lines, and taking it
// out left the other.
func TestContinueSeriesOnce(t *testing.T) {
	s, prof, id := episodeKeysFixture(t)
	ctx := context.Background()
	now := time.Now()
	for _, se := range []Season{season(1, 101, 102), season(2, 201)} {
		if err := s.SetSeason(ctx, "7", se, now); err != nil {
			t.Fatal(err)
		}
	}
	s.RecordPlay(ctx, prof.ID, "series/tmdb/7/e101", id(1), 600_000, false, now.Add(-time.Hour))
	s.RecordPlay(ctx, prof.ID, "series/tmdb/7/e102", id(2), 300_000, false, now)
	got, err := s.ContinueTitles(ctx, prof.ID, "2030-01-01", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Errorf("series 7 shows %d times: %v", len(got), got)
	}
	// Taking the latest out (as forgetTitleProgress does) leaves the other.
	s.ForgetProgress(ctx, prof.ID, "series/tmdb/7/e102")
	s.DismissContinue(ctx, prof.ID, TitleRef{Kind: "series", Source: "tmdb", ID: "7"}, now.Add(time.Second))
	got, _ = s.ContinueTitles(ctx, prof.ID, "2030-01-01", 10)
	if slices.Contains(got, "series/tmdb/7/e101") {
		t.Errorf("taken out of Continue Watching, still listed: %v", got)
	}
}
