package store

import (
	"context"
	"testing"
	"time"
)

// Episodes marked watched by mistake, then not watched: never played. One
// really watched, marked again and then not: last played at its last real
// play (decided 2026-12-10).
func TestUnmarkedOutOfHistory(t *testing.T) {
	s, prof, id := episodeKeysFixture(t)
	ctx := context.Background()
	played := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := s.RecordPlay(ctx, prof.ID, "series/tmdb/7/s1/e1", id(1), 0, true, played); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	titles := map[string]string{"series/tmdb/7/s1/e1": id(1), "series/tmdb/7/s1/e2": id(2), "series/tmdb/7/s2/e1": id(3)}
	if err := s.SetPlayed(ctx, prof.ID, titles, true, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlayed(ctx, prof.ID, titles, false, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	states, err := s.PersonalStates(ctx, prof.ID, []string{"series/tmdb/7/s1/e1", "series/tmdb/7/s1/e2"})
	if err != nil {
		t.Fatal(err)
	}
	if got := states["series/tmdb/7/s1/e1"].LastPlayedAt; !got.Equal(played) {
		t.Errorf("s1e1's last play after unmarking: %v, want its real one, %v", got, played)
	}
	if got := states["series/tmdb/7/s1/e2"].LastPlayedAt; !got.IsZero() {
		t.Errorf("s1e2's last play after unmarking: %v, want none", got)
	}
}
