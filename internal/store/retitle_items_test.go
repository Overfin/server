package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A series without any ID (its seasons and episodes keyed by their own
// items) identified by hand: what profiles did with its episodes follows
// them to the new series, by ID where TMDB's are known, by numbers where
// not.
func TestIdentifiedSeriesKeepsEpisodeMarks(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	one, two, three := 1, 2, 3
	if err := s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "series", Name: "Unknown Show", SortName: "unknown show"},
		{ID: id(1), Kind: "season", Name: "Season 1", SortName: "season 1", SeriesID: id(0), SeasonNumber: &one},
		{ID: id(2), Kind: "episode", Name: "Ep 2", SortName: "ep 2", SeriesID: id(0), SeasonID: id(1), SeasonNumber: &one, EpisodeNumber: &two},
		{ID: id(3), Kind: "episode", Name: "Ep 3", SortName: "ep 3", SeriesID: id(0), SeasonID: id(1), SeasonNumber: &one, EpisodeNumber: &three},
	}, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	// TMDB's own order knows episode 2 (by its ID), not episode 3.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO own_episodes (series, season, episode, tmdb_id) VALUES ('1399', 1, 2, 63057)`); err != nil {
		t.Fatal(err)
	}
	key := func(itemID string) string {
		var k string
		if err := s.db.QueryRowContext(ctx, `SELECT title_key FROM catalog_items WHERE id = ?`, itemID).Scan(&k); err != nil {
			t.Fatal(err)
		}
		return k
	}
	for _, ep := range []string{id(2), id(3)} {
		if !strings.HasPrefix(key(ep), "item/") {
			t.Fatalf("an episode of a series without IDs keyed %s", key(ep))
		}
		if err := s.RecordPlay(ctx, prof.ID, key(ep), ep, 0, true, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetOverride(ctx, id(0), "1399", time.Now()); err != nil {
		t.Fatal(err)
	}
	for ep, want := range map[string]string{id(2): "series/tmdb/1399/e63057", id(3): "series/tmdb/1399/s1/e3"} {
		if got := key(ep); got != want {
			t.Fatalf("episode keyed %s, want %s", got, want)
		}
		var played int
		if err := s.db.QueryRowContext(ctx, `SELECT played FROM profile_titles WHERE profile_id = ? AND title = ?`, prof.ID, want).Scan(&played); err != nil || played != 1 {
			t.Errorf("%s: watched %d %v", want, played, err)
		}
	}
	var left int
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM profile_titles WHERE title GLOB 'item/*'`).Scan(&left)
	if left != 0 {
		t.Errorf("%d marks left under the items' keys", left)
	}
}
