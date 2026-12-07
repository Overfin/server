package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// What listings sort by (migration 164) follows the items and their TMDB
// pages: a page arriving, changing, going, an item matched again or
// renamed. Each order is read from its index the way the site lists, and
// the other way round without one; what has no value comes last both
// ways, by name.
func TestListingKeysFollow(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	five := 5.0
	put := func(items ...CatalogItem) {
		t.Helper()
		if err := s.PutCatalog(ctx, items, 1); err != nil {
			t.Fatal(err)
		}
		s.RefreshTitleKeys(ctx)
	}
	check := func(what, sort string, ways ...[]int) {
		t.Helper()
		for i, desc := range []bool{listKeys[sort].descending, !listKeys[sort].descending} {
			var want []string
			for _, n := range ways[i] {
				want = append(want, id(n))
			}
			got, err := s.ListCatalog(ctx, ListQuery{Kinds: []string{"movie", "series"}, Sort: sort, Descending: desc, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s, by %s (descending %v): %v, want %v", what, sort, desc, got, want)
			}
		}
	}
	put(CatalogItem{ID: id(0), Kind: "movie", Name: "Zulu", SortName: "zulu", TMDB: "1", PremiereDate: "2001-01-01"},
		CatalogItem{ID: id(1), Kind: "movie", Name: "Mike", SortName: "mike", CommunityRating: &five},
		CatalogItem{ID: id(2), Kind: "series", Name: "Alpha", SortName: "alpha", TMDB: "2"})
	check("the files'", "name", []int{2, 1, 0}, []int{0, 1, 2})
	check("the files'", "premiereDate", []int{0, 2, 1}, []int{0, 2, 1})
	check("the files'", "communityRating", []int{1, 2, 0}, []int{1, 2, 0})

	// TMDB's pages: their names, dates and ratings come first.
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "1", Name: "Bravo", ReleaseDate: "1990-05-01", Rating: 7, Votes: 10}, []byte(`{}`), time.Now())
	s.SetTitleDetails(ctx, Title{Kind: "series", TMDB: "2", Name: "Yankee", ReleaseDate: "2020-01-01"}, []byte(`{}`), time.Now())
	check("TMDB's", "name", []int{0, 1, 2}, []int{2, 1, 0})
	check("TMDB's", "premiereDate", []int{2, 0, 1}, []int{0, 2, 1})
	check("TMDB's", "communityRating", []int{0, 1, 2}, []int{1, 0, 2})

	// A page changed, then one gone: the file's again.
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "1", Name: "Xray", ReleaseDate: "1990-05-01", Rating: 4, Votes: 10}, []byte(`{}`), time.Now())
	check("a page changed", "name", []int{1, 0, 2}, []int{2, 0, 1})
	check("a page changed", "communityRating", []int{1, 0, 2}, []int{0, 1, 2})
	if _, err := s.db.ExecContext(ctx, `DELETE FROM catalog_titles WHERE kind = 'series'`); err != nil {
		t.Fatal(err)
	}
	check("a page gone", "name", []int{2, 1, 0}, []int{0, 1, 2})

	// No longer matched, renamed: as the items now are.
	put(CatalogItem{ID: id(0), Kind: "movie", Name: "Zulu", SortName: "zulu", PremiereDate: "2001-01-01"},
		CatalogItem{ID: id(1), Kind: "movie", Name: "Echo", SortName: "echo", CommunityRating: &five},
		CatalogItem{ID: id(2), Kind: "series", Name: "Alpha", SortName: "alpha", TMDB: "2"})
	check("unmatched, renamed", "name", []int{2, 1, 0}, []int{0, 1, 2})
	check("unmatched, renamed", "communityRating", []int{1, 2, 0}, []int{1, 2, 0})
}

// A page whose rows are mostly further copies of titles already listed
// still fills up, from later reads.
func TestListingCopiesFillPages(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	var items []CatalogItem
	for i := range 40 {
		// Ten titles, four copies each, side by side by name.
		items = append(items, CatalogItem{ID: strings.Repeat("0", 30) + string(rune('a'+i/10)) + string(rune('a'+i%10)),
			Kind: "movie", Name: "Same", SortName: "same", TMDB: string(rune('A' + i%10)), LibraryID: "films"})
	}
	if err := s.PutCatalog(ctx, items, 1); err != nil {
		t.Fatal(err)
	}
	s.RefreshTitleKeys(ctx)
	var all []string
	for offset := 0; offset < 12; offset += 3 {
		page, err := s.ListCatalog(ctx, ListQuery{Kinds: []string{"movie"}, Sort: "name", Offset: offset, Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page...)
	}
	// Each title's lowest ID, in ID order (the names are the same).
	var want []string
	for i := range 10 {
		want = append(want, items[i].ID)
	}
	if !slices.Equal(all, want) {
		t.Errorf("pages: %v\nwant %v", all, want)
	}
	if every, _ := s.ListCatalog(ctx, ListQuery{Kinds: []string{"movie"}, Sort: "name", Limit: -1}); !slices.Equal(every, want) {
		t.Errorf("all at once: %v", every)
	}
}

// When a film or a series came (migration 166) follows what it comes
// from: a series' newest episode, arriving and going; a film's arrival,
// which its upgrades (a new item) keep; the arrivals changed or gone; an
// item matched again.
func TestLatestKeyFollows(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	base := time.Unix(1_700_000_000, 0)
	at := func(h int) time.Time { return base.Add(time.Duration(h) * time.Hour) }
	one := 1
	films := []CatalogItem{{ID: id(0), Kind: "movie", Name: "A", SortName: "a", TMDB: "1", AddedAt: at(1)},
		{ID: id(1), Kind: "movie", Name: "B", SortName: "b", TMDB: "2", AddedAt: at(2)}}
	show := CatalogItem{ID: id(2), Kind: "series", Name: "S", SortName: "s", AddedAt: at(0)}
	episode := []CatalogItem{{ID: id(3), Kind: "season", Name: "Season 1", SortName: "season 1", SeriesID: id(2), SeasonNumber: &one, AddedAt: at(5)},
		{ID: id(4), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(2), SeasonID: id(3), SeasonNumber: &one, EpisodeNumber: &one, AddedAt: at(5)}}
	put := func(items ...CatalogItem) {
		t.Helper()
		if err := s.PutCatalog(ctx, items, 1); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, order ...int) {
		t.Helper()
		var want []string
		for _, n := range order {
			want = append(want, id(n))
		}
		got, err := s.ListCatalog(ctx, ListQuery{Kinds: []string{"movie", "series"}, Sort: "latest", Descending: true, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
		// Every item's, as it would be worked out now.
		var off int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM catalog_items WHERE list_latest IS NOT
			coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived'
					AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at),
				(SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)),
			coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived'
					AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at),
			(SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id))`).Scan(&off); err != nil {
			t.Fatal(err)
		}
		if off != 0 {
			t.Errorf("%s: %d items' wrong", what, off)
		}
	}
	put(append(films, show)...)
	check("added", 1, 0, 2)

	put(append(append(films, show), episode...)...)
	check("a new episode", 2, 1, 0)

	// A's file replaced: A came when it first did.
	upgrade := CatalogItem{ID: id(5), Kind: "movie", Name: "A", SortName: "a", TMDB: "1", AddedAt: at(6)}
	put(films[0], films[1], show, upgrade)
	if err := s.DeleteCatalog(ctx, []string{id(0), id(3), id(4)}); err != nil {
		t.Fatal(err)
	}
	check("an upgrade, the episode gone", 1, 5, 2)

	exec(`UPDATE title_history SET at = ? WHERE tmdb = '1'`, at(9).Unix())
	check("an arrival later", 5, 1, 2)
	exec(`UPDATE title_history SET tmdb = '2' WHERE tmdb = '1'`)
	check("an arrival's TMDB ID changed", 5, 1, 2)
	exec(`UPDATE title_history SET at = ? WHERE tmdb = '2'`, at(-1).Unix())
	check("arrivals earlier", 5, 2, 1)
	exec(`DELETE FROM title_history WHERE tmdb = '2'`)
	check("arrivals gone", 5, 1, 2)

	upgrade.TMDB = "3"
	put(films[1], show, upgrade)
	check("matched again", 5, 1, 2)
	exec(`INSERT INTO title_history (event, kind, item_id, tmdb, at) VALUES ('arrived', 'movie', ?, '3', ?)`, id(5), at(-2).Unix())
	check("an arrival recorded", 1, 2, 5)
	films[1].AddedAt = at(-3)
	put(films[1], show, upgrade)
	check("added earlier", 2, 5, 1)
}
