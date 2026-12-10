package store

import (
	"context"
	"testing"
	"time"
)

// Episodes marked watched by mistake, then not watched: out of History.
func TestUnmarkedOutOfHistory(t *testing.T) {
	s, prof, id := episodeKeysFixture(t)
	ctx := context.Background()
	now := time.Now()
	titles := map[string]string{"series/tmdb/7/s1/e1": id(1), "series/tmdb/7/s1/e2": id(2), "series/tmdb/7/s2/e1": id(3)}
	if err := s.SetPlayed(ctx, prof.ID, titles, true, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlayed(ctx, prof.ID, titles, false, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	h, err := s.History(ctx, prof.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 0 {
		t.Errorf("unmarked titles still in History: %v", h)
	}
}
