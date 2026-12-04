package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The upgrade keeps the items' TMDB IDs as their matches: nothing is
// matched again but what had none.
func TestMatchesUpgrade(t *testing.T) {
	s := openAt(t, 71)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	// As a database of then holds them (PutCatalog writes what came after).
	for _, row := range [][]any{{id(0), "Heat", "949", "Heat (1995)"}, {id(1), "Unknown", nil, "Unknown (2001)"}} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO catalog_items (id, kind, name, sort_name, seen, tmdb, jellyfin_tmdb, folder_name, rating)
			VALUES (?, 'movie', ?, ?, 1, ?, ?, ?, '')`, row[0], row[1], row[1], row[2], row[2], row[3]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.MatchOf(ctx, id(1)); err != nil || ok {
		t.Fatalf("an unknown film matched: %v %v", ok, err)
	}
	if m, ok, _ := s.MatchOf(ctx, id(0)); !ok || m.TMDB != "949" || !m.Sure {
		t.Errorf("kept: %+v %v", m, ok)
	}
}

// A match gives the item its title, after an admin's choice and before
// the index's, holds when the item is indexed again, moves what profiles
// did with it, and is made again only when the item's names change.
func TestSetMatch(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	one := 1
	items := []CatalogItem{
		{ID: id(0), Kind: "series", Name: "19-2", SortName: "a", TMDB: "61546", FolderName: "19-2"},
		{ID: id(1), Kind: "episode", Name: "E1", SortName: "e", SeriesID: id(0), SeasonNumber: &one, EpisodeNumber: &one},
		{ID: id(2), Kind: "movie", Name: "Heat", SortName: "h", FolderName: "Heat (1995)", FileName: "Heat.mkv"},
	}
	s.PutCatalog(ctx, items, 1)
	s.RefreshTitleKeys(ctx)
	s.SetPlayed(ctx, prof.ID, map[string]string{"series/tmdb/61546/s1/e1": id(1)}, true, time.Now())

	m := Match{TMDB: "38527", Reasons: []MatchReason{{"several", "Several fit."}},
		Candidates: []MatchCandidate{{TMDB: "38527", Name: "19-2", Year: 2011, Score: 70}, {TMDB: "61546", Name: "19-2", Year: 2014, Score: 60}}}
	if err := s.SetMatch(ctx, id(0), m, "19-2", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	keys, _ := s.TitleKeys(ctx, []string{id(0), id(1)})
	if keys[id(0)] != "series/tmdb/38527" || keys[id(1)] != "series/tmdb/38527/s1/e1" {
		t.Errorf("keys: %v", keys)
	}
	if st, _ := s.PersonalStates(ctx, prof.ID, []string{"series/tmdb/38527/s1/e1"}); !st["series/tmdb/38527/s1/e1"].Played {
		t.Errorf("the mark didn't move: %v", st)
	}
	// Indexed again (still saying 61546): the match holds.
	s.PutCatalog(ctx, items, 2)
	s.RefreshTitleKeys(ctx)
	if keys, _ := s.TitleKeys(ctx, []string{id(0)}); keys[id(0)] != "series/tmdb/38527" {
		t.Errorf("indexed again: %v", keys)
	}
	got, ok, err := s.MatchOf(ctx, id(0))
	if err != nil || !ok || got.Sure || len(got.Candidates) != 2 || got.Reasons[0].Code != "several" {
		t.Errorf("kept: %+v %v %v", got, ok, err)
	}
	// An admin's choice comes first.
	s.SetOverride(ctx, id(0), "61546", time.Now())
	s.PutCatalog(ctx, items, 3)
	s.RefreshTitleKeys(ctx)
	if keys, _ := s.TitleKeys(ctx, []string{id(0)}); keys[id(0)] != "series/tmdb/61546" {
		t.Errorf("override: %v", keys)
	}
}
