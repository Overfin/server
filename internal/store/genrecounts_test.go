package store

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"
)

// counted is the genre list as it was read before migration 169: counted
// on the spot, over this server's items.
func counted(t *testing.T, s *Store, libraryID string) []GenreCount {
	t.Helper()
	where, args := "", []any(nil)
	if libraryID != "" {
		where, args = " AND catalog_items.library_id = ?", []any{libraryID}
	}
	rows, err := s.read.QueryContext(context.Background(), `SELECT g.name, count(DISTINCT g.kind || g.tmdb)
		FROM catalog_items JOIN catalog_details_genres g ON g.kind = catalog_items.kind AND g.tmdb = catalog_items.tmdb
		WHERE catalog_items.kind IN ('movie', 'series')`+where+` GROUP BY g.name`, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []GenreCount{}
	for rows.Next() {
		var g GenreCount
		if err := rows.Scan(&g.Name, &g.Count); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b GenreCount) int { return cmpName(a, b) })
	return out
}

func cmpName(a, b GenreCount) int {
	if a.Name != b.Name {
		if a.Name < b.Name {
			return -1
		}
		return 1
	}
	return 0
}

func sameCounts(t *testing.T, s *Store, what string, libraries ...string) {
	t.Helper()
	ctx := context.Background()
	for _, lib := range libraries {
		kept, err := s.CatalogGenres(ctx, lib, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(kept, cmpName)
		want := counted(t, s, lib)
		if !slices.Equal(kept, want) {
			t.Errorf("%s, library %q: kept %v, counted %v", what, lib, kept, want)
		}
	}
}

func setGenres(t *testing.T, s *Store, tmdb string, genres ...string) {
	t.Helper()
	list := "["
	for i, g := range genres {
		if i > 0 {
			list += ","
		}
		list += `"` + g + `"`
	}
	list += "]"
	if err := s.SetTitleDetails(context.Background(), Title{Kind: "movie", TMDB: tmdb, Name: "Film " + tmdb},
		[]byte(`{"genres":`+list+`}`), time.Now()); err != nil {
		t.Fatal(err)
	}
}

// The counts kept by migration 169 follow the items and their TMDB pages:
// an item arriving and going, a title's second copy, a move between
// libraries, a page's genres changed, a title deleted.
func TestGenreCountsFollow(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	libs := []string{"", "films", "films4k"}
	item := func(n int, tmdb, lib string) CatalogItem {
		return CatalogItem{ID: fmt.Sprintf("%032d", n), Kind: "movie", Name: "Film " + tmdb,
			SortName: "film " + tmdb, TMDB: tmdb, LibraryID: lib}
	}
	put := func(items ...CatalogItem) {
		t.Helper()
		if err := s.PutCatalog(ctx, items, 1); err != nil {
			t.Fatal(err)
		}
	}

	// A page before its item, and an item before its page.
	setGenres(t, s, "1", "Drama", "Crime")
	put(item(1, "1", "films"))
	sameCounts(t, s, "a page, then its item", libs...)
	put(item(2, "2", "films"))
	setGenres(t, s, "2", "Drama")
	sameCounts(t, s, "an item, then its page", libs...)

	// A second copy of the same title, in another library: the title counts
	// once across the libraries, once in each of them.
	put(item(3, "1", "films4k"))
	sameCounts(t, s, "a second copy", libs...)
	if got := countOf(t, s, "", "Drama"); got != 2 {
		t.Errorf("Drama across the libraries: %d, want 2", got)
	}
	if got := countOf(t, s, "films4k", "Crime"); got != 1 {
		t.Errorf("Crime in films4k: %d, want 1", got)
	}

	// Its genres change, then one is taken away.
	setGenres(t, s, "1", "Drama", "Thriller")
	sameCounts(t, s, "the page's genres changed", libs...)
	setGenres(t, s, "1")
	sameCounts(t, s, "a page without genres", libs...)
	setGenres(t, s, "1", "Drama", "Crime")
	sameCounts(t, s, "the genres back", libs...)

	// Moved to another library, and matched to another title.
	put(item(3, "1", "films"))
	sameCounts(t, s, "moved between libraries", libs...)
	put(item(3, "2", "films"))
	sameCounts(t, s, "matched to another title", libs...)

	// Items going, then the title itself.
	if err := s.DeleteCatalog(ctx, []string{fmt.Sprintf("%032d", 3)}); err != nil {
		t.Fatal(err)
	}
	sameCounts(t, s, "an item gone", libs...)
	if err := s.DeleteCatalog(ctx, []string{fmt.Sprintf("%032d", 1)}); err != nil {
		t.Fatal(err)
	}
	sameCounts(t, s, "the last item of a title gone", libs...)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM catalog_titles WHERE kind = 'movie' AND tmdb = '2'`); err != nil {
		t.Fatal(err)
	}
	sameCounts(t, s, "a title deleted", libs...)
}

func countOf(t *testing.T, s *Store, lib, name string) int {
	t.Helper()
	all, err := s.CatalogGenres(context.Background(), lib, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range all {
		if g.Name == name {
			return g.Count
		}
	}
	return 0
}

// On random libraries, the kept counts are what counting gives, through
// every change an index makes.
func TestGenreCountsMatchCounting(t *testing.T) {
	genres := []string{"Action", "Comedy", "Drama", "Horror", "Science Fiction"}
	libraries := []string{"films", "films4k", "kids", ""}
	for round := 0; round < 12; round++ {
		rng := rand.New(rand.NewSource(int64(round)))
		s, ctx := openTest(t), context.Background()
		live := map[int]bool{}
		for step := 0; step < 120; step++ {
			switch rng.Intn(5) {
			case 0, 1: // an item arrives, or is written again
				n := rng.Intn(25)
				tmdb := fmt.Sprint(1 + rng.Intn(8))
				lib := libraries[rng.Intn(len(libraries))]
				kind := "movie"
				if rng.Intn(6) == 0 {
					kind = "episode" // never counted
				}
				if err := s.PutCatalog(ctx, []CatalogItem{{ID: fmt.Sprintf("%032d", n), Kind: kind,
					Name: "Film " + tmdb, SortName: "film " + tmdb, TMDB: tmdb, LibraryID: lib}}, 1); err != nil {
					t.Fatal(err)
				}
				live[n] = true
			case 2: // an item goes
				for n := range live {
					if err := s.DeleteCatalog(ctx, []string{fmt.Sprintf("%032d", n)}); err != nil {
						t.Fatal(err)
					}
					delete(live, n)
					break
				}
			case 3: // a title's page, with none to three genres
				tmdb := fmt.Sprint(1 + rng.Intn(8))
				var gs []string
				for i := 0; i < rng.Intn(4); i++ {
					gs = append(gs, genres[rng.Intn(len(genres))])
				}
				setGenres(t, s, tmdb, gs...)
			case 4: // a page gone
				tmdb := fmt.Sprint(1 + rng.Intn(8))
				if _, err := s.db.ExecContext(ctx, `DELETE FROM catalog_titles WHERE kind = 'movie' AND tmdb = ?`, tmdb); err != nil {
					t.Fatal(err)
				}
			}
			sameCounts(t, s, fmt.Sprintf("round %d, step %d", round, step), "", "films", "films4k", "kids")
			if t.Failed() {
				return
			}
		}
		s.Close()
	}
}

// With a paired server holding titles for us, the counts are not the whole
// library's: the list counts them instead.
func TestGenreCountsLeftToCountingWithPeers(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	setGenres(t, s, "1", "Drama")
	if err := s.PutCatalog(ctx, []CatalogItem{{ID: fmt.Sprintf("%032d", 1), Kind: "movie",
		Name: "Film 1", SortName: "film 1", TMDB: "1", LibraryID: "films"}}, 1); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.keptGenres(ctx, ""); err != nil || !ok {
		t.Fatalf("without peers: ok %v, err %v", ok, err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO peers (id, public_key, name, state, record)
		VALUES ('p1', x'00', 'Theirs', 'paired', '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO peer_titles (peer_id, title_key, kind, library_id)
		VALUES ('p1', 'movie/tmdb/2', 'movie', 'theirs')`); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.keptGenres(ctx, ""); err != nil || ok {
		t.Fatalf("with a peer's titles: ok %v, err %v", ok, err)
	}
}
