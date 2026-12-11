package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// fixCopy is a copy of item whose file has the fingerprint of n.
func fixCopy(item string, n int) IndexedCopy {
	c := probedCopy(item, item, "v"+strings.Repeat("x", 25)+string(rune('a'+n)), 1080)
	c.Fingerprint = "1-" + strings.Repeat(string(rune('a'+n)), 32)
	return c
}

// A hand fix stays with the file: the same file added again, under a new
// item, keeps it (and takes its title back from the match the new item
// got); a file replaced by another loses it and is matched again.
func TestFixFollowsTheFile(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	key := func(itemID string) string {
		var k string
		s.db.QueryRowContext(ctx, `SELECT title_key FROM catalog_items WHERE id = ?`, itemID).Scan(&k)
		return k
	}
	s.PutCatalog(ctx, []CatalogItem{{ID: id(0), Kind: "movie", Name: "Wrong", SortName: "w", TMDB: "1", FolderName: "Heat (1995)"}}, 1)
	s.RefreshTitleKeys(ctx)
	if err := s.PutCopy(ctx, fixCopy(id(0), 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOverride(ctx, id(0), "2", time.Now()); err != nil {
		t.Fatal(err)
	}
	var waiting int
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM title_fixes WHERE item_id IS NOT NULL`).Scan(&waiting)
	if waiting != 0 {
		t.Errorf("a fix of a read file waits by its item")
	}

	// The file leaves; it comes back under a new item, which Overfin's
	// matching took for title 1.
	if err := s.DeleteCatalog(ctx, []string{id(0)}); err != nil {
		t.Fatal(err)
	}
	s.PutCatalog(ctx, []CatalogItem{{ID: id(1), Kind: "movie", Name: "Wrong", SortName: "w", TMDB: "1", FolderName: "Heat (1995)"}}, 2)
	s.RefreshTitleKeys(ctx)
	if err := s.SetMatch(ctx, id(1), Match{TMDB: "1", Sure: true}, "Heat (1995)", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if key(id(1)) != "movie/tmdb/1" {
		t.Fatalf("before its file is read: %s", key(id(1)))
	}
	if err := s.PutCopy(ctx, fixCopy(id(1), 0)); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.Overrides(ctx); key(id(1)) != "movie/tmdb/2" || o[id(1)] != "2" {
		t.Errorf("added again: %s %v", key(id(1)), o)
	}
	// A match pass doesn't take it back.
	if err := s.SetMatch(ctx, id(1), Match{TMDB: "1", Sure: true}, "Heat (1995)", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if key(id(1)) != "movie/tmdb/2" {
		t.Errorf("matched over the fix: %s", key(id(1)))
	}

	// Its file replaced by another, in place: identified afresh.
	if err := s.PutCopy(ctx, fixCopy(id(1), 1)); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.Overrides(ctx); len(o) != 0 {
		t.Errorf("a replaced file keeps the fix: %v", o)
	}
	if err := s.SetMatch(ctx, id(1), Match{TMDB: "3", Sure: true}, "Heat (1995)", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if key(id(1)) != "movie/tmdb/3" {
		t.Errorf("rematched: %s", key(id(1)))
	}
}

// A fix made before any of the item's files is read waits by the item,
// then goes to their fingerprints; a series' fix is its episodes' files',
// and episodes added later join it. Undoing it forgets every file's.
func TestFixWaitsForItsFiles(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	series := CatalogItem{ID: id(0), Kind: "series", Name: "Show", SortName: "show", TMDB: "1", FolderName: "Show"}
	season := CatalogItem{ID: id(1), Kind: "season", Name: "S1", SortName: "s1", SeriesID: id(0), SeasonNumber: n(1)}
	episode := func(i, e int) CatalogItem {
		return CatalogItem{ID: id(i), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0), SeasonID: id(1),
			SeasonNumber: n(1), EpisodeNumber: n(e)}
	}
	s.PutCatalog(ctx, []CatalogItem{series, season, episode(2, 1), episode(3, 2)}, 1)
	s.RefreshTitleKeys(ctx)
	if err := s.SetOverride(ctx, id(0), "9", time.Now()); err != nil {
		t.Fatal(err)
	}
	count := func(q string) int {
		var c int
		if err := s.db.QueryRowContext(ctx, q).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if count(`SELECT count(*) FROM title_fixes WHERE item_id IS NOT NULL`) != 1 {
		t.Fatal("not waiting by its item")
	}
	s.PutCopy(ctx, fixCopy(id(2), 0))
	if count(`SELECT count(*) FROM title_fixes WHERE item_id IS NOT NULL`) != 0 || count(`SELECT count(*) FROM title_fix_files`) != 1 {
		t.Errorf("not moved to its file")
	}
	s.PutCopy(ctx, fixCopy(id(3), 1))
	s.PutCatalog(ctx, []CatalogItem{series, season, episode(2, 1), episode(3, 2), episode(4, 3)}, 2)
	s.PutCopy(ctx, fixCopy(id(4), 2))
	if c := count(`SELECT count(*) FROM title_fix_files`); c != 3 {
		t.Errorf("%d of the episodes' files carry the fix", c)
	}
	// Its first two episodes replaced: the third keeps the series fixed.
	s.PutCopy(ctx, fixCopy(id(2), 5))
	s.PutCopy(ctx, fixCopy(id(3), 6))
	if o, _ := s.Overrides(ctx); o[id(0)] != "9" {
		t.Errorf("a series' fix lost with some of its files: %v", o)
	}
	if err := s.ClearOverride(ctx, id(0)); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM title_fixes`)+count(`SELECT count(*) FROM title_fix_files`) != 0 {
		t.Errorf("undone, the fix is kept")
	}
}

// Migration 147 moves the fixes kept by item to their files'
// fingerprints (a series', its episodes'); one whose files aren't read
// waits by its item.
func TestUpgradeMovesFixesToFiles(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, 146)
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	fp := func(n int) string { return "1-" + strings.Repeat(string(rune('a'+n)), 32) }
	for _, q := range []string{
		`INSERT INTO catalog_items (id, kind, name, sort_name, rating, seen) VALUES
			('` + id(0) + `', 'movie', 'F', 'f', '', 1), ('` + id(1) + `', 'series', 'S', 's', '', 1),
			('` + id(2) + `', 'episode', 'E', 'e', '', 1), ('` + id(3) + `', 'movie', 'U', 'u', '', 1)`,
		`UPDATE catalog_items SET series_id = '` + id(1) + `' WHERE id = '` + id(2) + `'`,
		`INSERT INTO catalog_copies (copy_id, item_id, source_id, position, fingerprint, etag, size, modified, duration_ms,
			facts, jellyfin_streams, minimal, served_hash) VALUES
			('va', '` + id(0) + `', '` + id(0) + `', 0, '` + fp(0) + `', 'e', 1, 1, 1, '{}', '{}', 0, ''),
			('vb', '` + id(2) + `', '` + id(2) + `', 0, '` + fp(1) + `', 'e', 1, 1, 1, '{}', '{}', 0, '')`,
		`INSERT INTO title_overrides (item_id, tmdb, set_at) VALUES ('` + id(0) + `', '10', 5), ('` + id(1) + `', '20', 6),
			('` + id(3) + `', '30', 7)`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	rows, err := s.db.QueryContext(ctx, `SELECT ff.fingerprint, f.tmdb FROM title_fix_files ff JOIN title_fixes f ON f.id = ff.fix_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var f, tmdb string
		rows.Scan(&f, &tmdb)
		files[f] = tmdb
	}
	rows.Close()
	if len(files) != 2 || files[fp(0)] != "10" || files[fp(1)] != "20" {
		t.Errorf("files: %v", files)
	}
	var waiting string
	s.db.QueryRowContext(ctx, `SELECT group_concat(item_id || '=' || tmdb) FROM title_fixes WHERE item_id IS NOT NULL`).Scan(&waiting)
	if waiting != id(3)+"=30" {
		t.Errorf("waiting: %q", waiting)
	}
	if o, _ := s.Overrides(ctx); len(o) != 3 || o[id(0)] != "10" || o[id(1)] != "20" || o[id(3)] != "30" {
		t.Errorf("overrides: %v", o)
	}
}

// A hand-fixed file back under a new item is written as fixed at once,
// found through the index's fingerprint of its file (a series', its
// episodes'): it arrives under the fixed title, and once its copy is read
// nothing is retitled, so marks made on the title it was wrongly taken
// for stay there.
func TestFixedFileBackUnderANewItem(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	tmdbOf := func(itemID string) string {
		var v string
		s.db.QueryRowContext(ctx, `SELECT coalesce(tmdb, '') FROM catalog_items WHERE id = ?`, itemID).Scan(&v)
		return v
	}
	arrived := func(tmdb string) int {
		var c int
		s.db.QueryRowContext(ctx, `SELECT count(*) FROM title_history WHERE event = 'arrived' AND tmdb = ?`, tmdb).Scan(&c)
		return c
	}
	file := func(path, item string, fp int) IndexFile {
		return IndexFile{Path: path, Library: "lib", Title: "t", Size: 1, Modified: time.Unix(1, 0),
			Fingerprint: fixCopy(item, fp).Fingerprint, ItemID: item, SourceID: item, AddedAt: time.Now()}
	}

	// A film, its file fixed to title 2, leaves.
	s.PutCatalog(ctx, []CatalogItem{{ID: id(0), Kind: "movie", Name: "Wrong", SortName: "w", TMDB: "1", FolderName: "Heat (1995)"}}, 1)
	s.RefreshTitleKeys(ctx)
	s.PutCopy(ctx, fixCopy(id(0), 0))
	if err := s.SetOverride(ctx, id(0), "2", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCatalog(ctx, []string{id(0)}); err != nil {
		t.Fatal(err)
	}
	// Someone's mark on title 1, from another file since gone.
	_, prof, err := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlayed(ctx, prof.ID, map[string]string{"movie/tmdb/1": ""}, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Back under a new item the index took for title 1.
	if err := s.WriteIndex(ctx, IndexWrite{Library: "lib", Pass: 2, At: time.Now(),
		Items:  []CatalogItem{{ID: id(1), Kind: "movie", Name: "Wrong", SortName: "w", TMDB: "1", FolderName: "Heat (1995)"}},
		Titles: []TitleFiles{{Title: "t", Files: []IndexFile{file("/m/heat.mkv", id(1), 0)}}}}); err != nil {
		t.Fatal(err)
	}
	if got := tmdbOf(id(1)); got != "2" {
		t.Errorf("film back: written as %q, before its copy is read", got)
	}
	// Title 1's arrival is the film's first, before the fix.
	if arrived("1") != 1 || arrived("2") != 1 {
		t.Errorf("arrived under title 1: %d, title 2: %d", arrived("1"), arrived("2"))
	}
	s.RefreshTitleKeys(ctx)
	if err := s.PutCopy(ctx, fixCopy(id(1), 0)); err != nil {
		t.Fatal(err)
	}
	var marks int
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM profile_titles WHERE profile_id = ? AND title = 'movie/tmdb/1' AND played = 1`, prof.ID).Scan(&marks)
	if marks != 1 || tmdbOf(id(1)) != "2" {
		t.Errorf("after its copy: marks on title 1 %d, film %q", marks, tmdbOf(id(1)))
	}

	// A series, one of its episodes' files fixing it to title 20, leaves;
	// back under new items, its episodes in the same write.
	series := func(i int, tmdb string) CatalogItem {
		return CatalogItem{ID: id(i), Kind: "series", Name: "Show", SortName: "show", TMDB: tmdb, FolderName: "Show"}
	}
	episode := func(i, seriesID int) CatalogItem {
		return CatalogItem{ID: id(i), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(seriesID), SeasonNumber: n(1), EpisodeNumber: n(1)}
	}
	s.PutCatalog(ctx, []CatalogItem{series(10, "10"), episode(11, 10)}, 3)
	s.RefreshTitleKeys(ctx)
	s.PutCopy(ctx, fixCopy(id(11), 2))
	if err := s.SetOverride(ctx, id(10), "20", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCatalog(ctx, []string{id(11), id(10)}); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteIndex(ctx, IndexWrite{Library: "lib", Pass: 4, At: time.Now(),
		Items:  []CatalogItem{series(12, "10"), episode(13, 12)},
		Titles: []TitleFiles{{Title: "show", Files: []IndexFile{file("/s/e1.mkv", id(13), 2)}}}}); err != nil {
		t.Fatal(err)
	}
	if got := tmdbOf(id(12)); got != "20" {
		t.Errorf("series back: written as %q, before its copies are read", got)
	}
}
