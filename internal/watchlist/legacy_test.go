package watchlist

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/overfin/server/internal/store"
)

// A row migration 002 left as "item_…" (from before title IDs) can't be
// seen, listed or removed: it doesn't count toward Max.
func TestLegacyItemRowsDontFillTheList(t *testing.T) {
	ctx := context.Background()
	db, err := store.OpenModule(ctx, "watchlist", filepath.Join(t.TempDir(), "w.db"), Feature{}.Info().Migrations, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.ExecContext(ctx, `INSERT INTO watchlist (profile_id, item_id, added_at) VALUES ('p1', 'item_0123', 1)`)
	for i := range Max - 1 {
		db.ExecContext(ctx, `INSERT INTO watchlist (profile_id, item_id, added_at) VALUES ('p1', ?, 1)`, "title_movie_tmdb_"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	Add(ctx, db, "p1", "title_movie_tmdb_new")
	var n int
	db.QueryRowContext(ctx, `SELECT count(*) FROM watchlist WHERE profile_id = 'p1' AND item_id = 'title_movie_tmdb_new'`).Scan(&n)
	if n != 1 {
		t.Errorf("a dead legacy row filled the list: the %dth title refused", Max)
	}
}
