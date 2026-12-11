package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A film identified by hand: its key and what profiles did with it move to
// the title it is, indexing it again doesn't undo it, and undoing it
// moves everything back. A copy still the old title keeps what was done.
func TestOverrides(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	film := CatalogItem{ID: id(0), Kind: "movie", Name: "Wrong", SortName: "w", TMDB: "1"}
	s.PutCatalog(ctx, []CatalogItem{film}, 1)
	s.RefreshTitleKeys(ctx)
	s.RecordPlay(ctx, prof.ID, "movie/tmdb/1", id(0), 0, true, time.Now())
	key := func(itemID string) string {
		var k string
		s.db.QueryRowContext(ctx, `SELECT title_key FROM catalog_items WHERE id = ?`, itemID).Scan(&k)
		return k
	}
	played := func(title string) bool {
		var n int
		s.db.QueryRowContext(ctx, `SELECT count(*) FROM profile_titles WHERE title = ? AND played = 1`, title).Scan(&n)
		return n == 1
	}

	if err := s.SetOverride(ctx, id(0), "2", time.Now()); err != nil {
		t.Fatal(err)
	}
	if key(id(0)) != "movie/tmdb/2" || !played("movie/tmdb/2") || played("movie/tmdb/1") {
		t.Errorf("set: %s", key(id(0)))
	}
	s.PutCatalog(ctx, []CatalogItem{film}, 2) // the index still says 1
	s.RefreshTitleKeys(ctx)
	if o, _ := s.Overrides(ctx); key(id(0)) != "movie/tmdb/2" || o[id(0)] != "2" {
		t.Errorf("after a read: %s %v", key(id(0)), o)
	}
	if err := s.ClearOverride(ctx, id(0)); err != nil {
		t.Fatal(err)
	}
	if key(id(0)) != "movie/tmdb/1" || !played("movie/tmdb/1") {
		t.Errorf("cleared: %s", key(id(0)))
	}

	// Two copies of title 1; one is really 3: the watch stays with 1.
	s.PutCatalog(ctx, []CatalogItem{{ID: id(1), Kind: "movie", Name: "Copy", SortName: "c", TMDB: "1"}}, 2)
	s.RefreshTitleKeys(ctx)
	s.SetOverride(ctx, id(0), "3", time.Now())
	if key(id(0)) != "movie/tmdb/3" || !played("movie/tmdb/1") || played("movie/tmdb/3") {
		t.Errorf("shared: %s", key(id(0)))
	}
	if err := s.SetOverride(ctx, id(5), "3", time.Now()); err != ErrNotFound {
		t.Errorf("unknown item: %v", err)
	}
}

// Undoing a hand fix puts the item back on the index's title, to check:
// never as sure (the index's ID is often the very title the admin fixed),
// with the doubts Overfin had kept, else one saying it was undone.
func TestClearOverrideLeavesItToCheck(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	plain, doubted := strings.Repeat("0", 31)+"a", strings.Repeat("0", 31)+"b"
	s.PutCatalog(ctx, []CatalogItem{
		{ID: plain, Kind: "movie", Name: "Dune", SortName: "dune", TMDB: "841", FolderName: "Dune (1984)"},
		{ID: doubted, Kind: "movie", Name: "Dune", SortName: "dune", TMDB: "841", FolderName: "Dune"},
	}, 1)
	s.RefreshTitleKeys(ctx)
	several := []MatchReason{{Code: "several", Text: "Several titles on TMDB fit."}}
	if err := s.SetMatch(ctx, doubted, Match{TMDB: "438631", Reasons: several,
		Candidates: []MatchCandidate{{TMDB: "438631", Name: "Dune"}, {TMDB: "841", Name: "Dune"}}}, "Dune", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{plain, doubted} {
		if err := s.SetOverride(ctx, item, "438631", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := s.ClearOverride(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	m, ok, err := s.MatchOf(ctx, plain)
	if err != nil || !ok || m.Sure || m.TMDB != "841" || len(m.Reasons) != 1 || m.Reasons[0].Code != "undone" {
		t.Errorf("undone, never matched: %+v %v %v", m, ok, err)
	}
	m, ok, err = s.MatchOf(ctx, doubted)
	if err != nil || !ok || m.Sure || m.TMDB != "841" || len(m.Reasons) != 1 || m.Reasons[0].Code != "several" || len(m.Candidates) != 2 {
		t.Errorf("undone, matched with doubts: %+v %v %v", m, ok, err)
	}
	// Shown to check in Identification.
	titles, err := s.LibraryTitles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, lt := range titles {
		if lt.Unsure == nil {
			t.Errorf("%s not to check", lt.ItemID)
		}
	}
}

// Back to the index's title, for an item Overfin had matched otherwise:
// the next pass keeps the index's, and what profiles did stays with it.
func TestClearOverrideOverAMatch(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	item := strings.Repeat("0", 31) + "a"
	film := CatalogItem{ID: item, Kind: "movie", Name: "Dune", SortName: "dune", TMDB: "841", FolderName: "Dune (1984)"}
	s.PutCatalog(ctx, []CatalogItem{film}, 1)
	if err := s.SetMatch(ctx, item, Match{TMDB: "438631"}, "Dune (1984)", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	s.PutCatalog(ctx, []CatalogItem{film}, 2)
	s.RefreshTitleKeys(ctx)
	s.SetOverride(ctx, item, "999", time.Now())
	if err := s.ClearOverride(ctx, item); err != nil {
		t.Fatal(err)
	}
	s.RecordPlay(ctx, prof.ID, "movie/tmdb/841", item, 0, true, time.Now())
	s.PutCatalog(ctx, []CatalogItem{film}, 3) // the next pass
	s.RefreshTitleKeys(ctx)
	var key string
	s.db.QueryRowContext(ctx, `SELECT title_key FROM catalog_items WHERE id = ?`, item).Scan(&key)
	if key != "movie/tmdb/841" {
		t.Errorf("after the next pass: %s", key)
	}
}

// A hand fix undone on a film and a series Overfin had no TMDB title for:
// what profiles did goes back with the files, to the keys they have again
// (the film's own, the series' episodes' own).
func TestClearOverrideWithoutAMatch(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	one := 1
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "movie", Name: "Home video", SortName: "h"},
		{ID: id(1), Kind: "series", Name: "Home show", SortName: "s"},
		{ID: id(2), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(1), SeasonNumber: &one, EpisodeNumber: &one},
	}, 1)
	s.RefreshTitleKeys(ctx)
	if err := s.SetOverride(ctx, id(0), "11", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOverride(ctx, id(1), "22", time.Now()); err != nil {
		t.Fatal(err)
	}
	keys, _ := s.TitleKeys(ctx, []string{id(0), id(2)})
	if keys[id(0)] != "movie/tmdb/11" || !strings.HasPrefix(keys[id(2)], "series/tmdb/22/") {
		t.Fatalf("fixed: %v", keys)
	}
	s.RecordPlay(ctx, prof.ID, keys[id(0)], id(0), 0, true, time.Now())
	s.RecordPlay(ctx, prof.ID, keys[id(2)], id(2), 0, true, time.Now())
	for _, item := range []string{id(0), id(1)} {
		if err := s.ClearOverride(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	keys, _ = s.TitleKeys(ctx, []string{id(0), id(2)})
	for _, item := range []string{id(0), id(2)} {
		var n int
		s.db.QueryRowContext(ctx, `SELECT count(*) FROM profile_titles WHERE title = ? AND played = 1`, keys[item]).Scan(&n)
		if !strings.HasPrefix(keys[item], "item/") || n != 1 {
			t.Errorf("%s undone: key %s, watched %d", item, keys[item], n)
		}
	}
}
