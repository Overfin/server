package store

import (
	"context"
	"testing"
	"time"
)

// TMDB switched off: its collections (names, overviews, pictures) go
// with its titles.
func TestForgetTMDBTakesCollections(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.SetCollection(ctx, Collection{ID: 10, Name: "Saga", Overview: "TMDB's text", Parts: []string{"1"}},
		[]Title{{Kind: "movie", TMDB: "1", Name: "Film"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO collections_to_find (tmdb) VALUES ('2')`); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetTMDB(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"collections", "collections_to_find"} {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d rows left %v", table, n, err)
		}
	}
}
