package store

import (
	"context"
	"testing"
	"time"
)

// A refresh of every age doesn't overwrite a title's ratings kept while it
// waited for the writer with ages from older ones.
func TestRefreshAgesKeepsNewerRatings(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	// Rated PG (8) in the US.
	if err := s.SetTitleRatings(ctx, RatedTitle{"movie", "1"}, map[string][]string{"US": {"PG"}}, "", "", now); err != nil {
		t.Fatal(err)
	}
	// A writer (as SetTitleRatings does) re-rates it R (17), in a
	// transaction not committed yet.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tx.ExecContext(ctx, `DELETE FROM title_ratings WHERE kind = 'movie' AND tmdb = '1'`)
	tx.ExecContext(ctx, `INSERT INTO title_ratings (kind, tmdb, country, certification) VALUES ('movie', '1', 'US', 'R')`)
	if err := setTitleAge(ctx, tx, "movie", "1", map[string][]string{"US": {"R"}}, ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.RefreshTitleAges(ctx) }() // reads PG, then waits for the writer
	time.Sleep(300 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var age int
	s.db.QueryRowContext(ctx, `SELECT age FROM title_ages WHERE kind = 'movie' AND tmdb = '1'`).Scan(&age)
	if age != 17 {
		t.Errorf("rated R, but its kept age is %d: a kids profile of 8 sees it", age)
	}
	if ok, _ := s.TitleAllowed(ctx, Ceiling{MaxAge: 8}, "movie", "1"); ok {
		t.Error("an R film is allowed to a kids profile of 8")
	}
}

// A refresh of the ages that failed after a change of ratings country is
// tried again the next time the country is saved.
func TestRatingsCountryRefreshRetried(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	if err := s.SetRatingsCountry(ctx, "US"); err != nil {
		t.Fatal(err)
	}
	s.SetTitleRatings(ctx, RatedTitle{"movie", "1"}, map[string][]string{"US": {"PG"}, "FR": {"16"}}, "", "", now)
	// The refresh fails once.
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_ages BEFORE INSERT ON title_ages BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRatingsCountry(ctx, "FR"); err == nil {
		t.Fatal("expected the refresh to fail")
	}
	s.db.ExecContext(ctx, `DROP TRIGGER fail_ages`)
	// The operator saves again.
	if err := s.SetRatingsCountry(ctx, "FR"); err != nil {
		t.Fatal(err)
	}
	var age int
	s.db.QueryRowContext(ctx, `SELECT age FROM title_ages WHERE kind = 'movie' AND tmdb = '1'`).Scan(&age)
	if age != 16 {
		t.Errorf("ratings country FR, but the film's age is %d (the US's)", age)
	}
}

// Artwork fetched before a language change, and not fetched again (its
// title no longer held), is still purged once too old.
func TestArtworkPurgedAfterLanguageChange(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	old := time.Now().Add(-365 * 24 * time.Hour)
	target := ArtworkTarget{Kind: "movie", TMDB: "949"}
	if err := s.SetArtwork(ctx, target, map[string]map[string]string{
		"movie/tmdb/949": {"poster": "/abcdefgh1234.jpg"},
	}, old); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTMDBLanguage(ctx, "fr"); err != nil {
		t.Fatal(err)
	}
	// Everything fetched before now is too old: purge it.
	if err := s.PurgeArtwork(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	art, err := s.Artwork(ctx, []string{"movie/tmdb/949"})
	if err != nil {
		t.Fatal(err)
	}
	if len(art["movie/tmdb/949"]) != 0 {
		t.Errorf("artwork fetched a year ago survives the purge: %v", art)
	}
}
