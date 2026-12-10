package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// A profile limited to a category that excepts another (Series,
// but not Anime) must not see a title that can't be placed yet: one whose
// TMDB page (genres, keywords) isn't fetched yet may well be in the
// excepted category (rule 42: what can't be placed in a category is hidden
// from a profile limited to some; hidden tags already hide titles whose
// keywords aren't known yet).
func TestExceptedCategoryUnknownTitle(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(0), Kind: "series", Name: "The Wire", SortName: "a", TMDB: "5", LibraryID: "series"},
		{ID: id(1), Kind: "series", Name: "Frieren", SortName: "b", TMDB: "4", LibraryID: "series"},
		// Just added: its TMDB page not fetched yet (an anime, as it'll turn out).
		{ID: id(2), Kind: "series", Name: "Naruto", SortName: "c", TMDB: "6", LibraryID: "series"},
	}, 1)
	s.SetTitleDetails(ctx, Title{Kind: "series", TMDB: "5", Name: "The Wire"}, []byte(`{}`), now)
	s.SetTitleDetails(ctx, Title{Kind: "series", TMDB: "4", Name: "Frieren"}, []byte(`{}`), now)
	keywordsOf(t, s, "series", "5")
	keywordsOf(t, s, "series", "4", "anime")
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	anime := &Category{Names: map[string]string{"en": "Anime"}, Rules: CategoryRules{Tags: []string{"anime"}}}
	if err := s.SaveCategory(ctx, anime); err != nil {
		t.Fatal(err)
	}
	series := &Category{Names: map[string]string{"en": "Series"}, Rules: CategoryRules{Kinds: []string{"series"}, Except: []string{anime.ID}}}
	if err := s.SaveCategory(ctx, series); err != nil {
		t.Fatal(err)
	}
	f, err := s.CategoryFilterOf(ctx, series.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := Access{Categories: []*CategoryFilter{f}}
	got, err := s.ListCatalog(ctx, ListQuery{Access: &a, Sort: "name", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{id(0)}) {
		t.Errorf("a profile limited to Series-but-not-Anime lists %v, want only The Wire (%s): Naruto's keywords aren't known yet", got, id(0))
	}
	allowed, _, err := s.AllowedItems(ctx, a, []string{id(2)})
	if err != nil || allowed[id(2)] {
		t.Errorf("Naruto allowed: %v %v", allowed, err)
	}
	// The same title, for a profile with the tag hidden: hidden until known.
	b := Access{BlockedTags: []string{"anime"}}
	if allowed, _, _ := s.AllowedItems(ctx, b, []string{id(2)}); allowed[id(2)] {
		t.Error("hidden tags: Naruto allowed (control)")
	}
	// Its page fetched, Naruto turns out not to be anime here: listed.
	s.SetTitleDetails(ctx, Title{Kind: "series", TMDB: "6", Name: "Naruto"}, []byte(`{}`), now)
	keywordsOf(t, s, "series", "6")
	if allowed, _, err := s.AllowedItems(ctx, a, []string{id(2)}); err != nil || !allowed[id(2)] {
		t.Errorf("Naruto, known not to be anime: %v %v", allowed, err)
	}
}
