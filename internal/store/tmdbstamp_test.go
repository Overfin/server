package store

import (
	"context"
	"testing"
	"time"
)

// A write of TMDB's data stamped before ForgetTMDB writes nothing; one
// stamped after, or not stamped, does. ForgetTMDB tells the gateway too.
func TestTMDBWritesAfterForget(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	scales := func() int {
		t.Helper()
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM rating_scales`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	level := map[string][]RatingLevel{"US": {{Certification: "G", Position: 1}}}
	before := s.StampTMDB(ctx)
	access, _ := s.AccessChange(ctx)
	if err := s.ForgetTMDB(ctx); err != nil {
		t.Fatal(err)
	}
	if now, _ := s.AccessChange(ctx); now <= access {
		t.Errorf("access change %d after ForgetTMDB, was %d: the gateway isn't told", now, access)
	}
	if err := s.SetRatingScales(before, "movie", level); err != nil {
		t.Fatal(err)
	}
	if err := s.PutTitles(before, []Title{{Kind: "movie", TMDB: "550", Name: "Fight Club"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := scales(); n != 0 {
		t.Errorf("%d scales kept from before the removal", n)
	}
	var titles int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM catalog_titles`).Scan(&titles); err != nil || titles != 0 {
		t.Errorf("%d titles kept from before the removal (%v)", titles, err)
	}
	if err := s.SetRatingScales(s.StampTMDB(ctx), "movie", level); err != nil {
		t.Fatal(err)
	}
	if n := scales(); n == 0 {
		t.Error("scales stamped after the removal not kept")
	}
}

// ForgetTMDB waits for a write of TMDB's data under way, then deletes it.
func TestForgetWaitsForAWrite(t *testing.T) {
	s := openTest(t)
	ctx := s.StampTMDB(context.Background())
	done, ok := s.tmdbWrite(ctx)
	if !ok {
		t.Fatal("not allowed to write")
	}
	forgot := make(chan error)
	go func() { forgot <- s.ForgetTMDB(context.Background()) }()
	select {
	case <-forgot:
		t.Fatal("ForgetTMDB didn't wait for the write under way")
	case <-time.After(100 * time.Millisecond):
	}
	done()
	if err := <-forgot; err != nil {
		t.Fatal(err)
	}
	if _, ok := s.tmdbWrite(ctx); ok {
		t.Error("a write stamped before the removal allowed after it")
	}
}
