package api_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// The newest titles' pool is cut at 200 (recentPool): titles added in the same
// second are cut the same way on every read, so the pages of one list
// agree (each page reads the list again).
func TestRecentRecommendationsSameEachRead(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	now := time.Now()
	lib := fmt.Sprintf("%032x", 0xf2)
	var items []store.CatalogItem
	for i := range 205 {
		name := fmt.Sprintf("Film %03d", i)
		items = append(items, store.CatalogItem{ID: fmt.Sprintf("%032x", i+1), Kind: "movie", Name: name, SortName: name, TMDB: strconv.Itoa(i + 1), LibraryID: lib})
	}
	if err := st.PutCatalog(ctx, items, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	for _, it := range items {
		st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: it.TMDB, Name: it.Name, Genres: []store.TitleGenre{{ID: 18, Name: "g"}}}, []byte(`{}`), now)
		st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: it.TMDB}, map[string][]string{"US": {"R"}}, "2000-01-01", "2000-01-01", now)
	}
	var first []string
	for range 15 {
		var p struct{ Items []struct{ Name string } }
		if code := get(t, srv, "/api/v1/titles/recommended?scope=recent&limit=50", &p); code != 200 || len(p.Items) == 0 {
			t.Fatalf("%d %+v", code, p)
		}
		var names []string
		for _, it := range p.Items {
			names = append(names, it.Name)
		}
		if first == nil {
			first = names
		} else if !slices.Equal(names, first) {
			t.Fatalf("read again, another list:\n%v\n%v", names, first)
		}
	}
}
