package store

import (
	"context"
	"testing"
	"time"
)

// Migration 171 dates each title's fetch 121 days back: due for the titles
// keeper (fresh for 120 days), its artwork still kept (150 days).
func TestTitleMakersRefetch(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, 170)
	now := time.Now()
	film := ArtworkTarget{Kind: "movie", TMDB: "10378"}
	if err := s.SetArtwork(ctx, film, map[string]map[string]string{film.Key(): {"poster": "/poster1234.jpg"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var at int64
	if err := s.db.QueryRowContext(ctx, `SELECT fetched_at FROM artwork_fetched WHERE key = ?`, film.Key()).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if fetched := time.Unix(at, 0); !fetched.Before(now.Add(-120*24*time.Hour)) || !fetched.After(now.Add(-150*24*time.Hour)) {
		t.Errorf("fetched at %v: not between 150 and 120 days ago", fetched)
	}
	if err := s.PurgeArtwork(ctx, now.Add(-150*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if art, _ := s.Artwork(ctx, []string{film.Key()}); art[film.Key()]["poster"] != "/poster1234.jpg" {
		t.Errorf("artwork kept: %v", art)
	}
}
