package api_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// The history: each film and episode played, the last played first, with
// its date; a series is no line of its own; page after page.
func TestHistory(t *testing.T) {
	p := playedServer(t, options{})
	srv, st := p.srv, p.st
	ctx := context.Background()
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	one, two := 1, 2
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "movie", Name: "Heat", SortName: "Heat", TMDB: "949"},
		{ID: id(10), Kind: "series", Name: "Dark", SortName: "Dark", TMDB: "70523"},
		{ID: id(11), Kind: "episode", Name: "E1", SortName: "E1", SeriesID: id(10), SeasonNumber: &one, EpisodeNumber: &one},
		{ID: id(12), Kind: "episode", Name: "E2", SortName: "E2", SeriesID: id(10), SeasonNumber: &one, EpisodeNumber: &two},
	}, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	owner := ownerID(t, srv)

	type page struct {
		Items []struct {
			ID        string
			UserState *struct{ LastPlayedAt string }
		}
		NextCursor string
	}
	list := func(path string) page {
		t.Helper()
		var out page
		if code := get(t, srv, path, &out); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		return out
	}
	if h := list("/api/v1/titles/history"); len(h.Items) != 0 {
		t.Fatalf("nothing played yet: %+v", h)
	}

	now := time.Now()
	st.SetPlayed(ctx, owner, map[string]string{"movie/tmdb/949": id(1)}, true, now.Add(-3*time.Hour))
	st.SetPlayed(ctx, owner, map[string]string{"series/tmdb/70523/s1/e1": id(11)}, true, now.Add(-2*time.Hour))
	st.SetPlayed(ctx, owner, map[string]string{"series/tmdb/70523/s1/e2": id(12)}, true, now.Add(-time.Hour))
	// A series' own row (a favorite with a date) is no line.
	st.SetPlayed(ctx, owner, map[string]string{"series/tmdb/70523": id(10)}, true, now)

	h := list("/api/v1/titles/history")
	want := []string{"title_series_tmdb_70523_s1_e2", "title_series_tmdb_70523_s1_e1", "title_movie_tmdb_949"}
	if len(h.Items) != len(want) {
		t.Fatalf("history: %+v", h)
	}
	for i, it := range h.Items {
		if it.ID != want[i] || it.UserState == nil || it.UserState.LastPlayedAt == "" {
			t.Errorf("line %d: %+v, want %s with its date", i, it, want[i])
		}
	}

	// Page after page.
	first := list("/api/v1/titles/history?limit=2")
	if len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first page: %+v", first)
	}
	if rest := list("/api/v1/titles/history?limit=2&cursor=" + first.NextCursor); len(rest.Items) != 1 || rest.Items[0].ID != want[2] || rest.NextCursor != "" {
		t.Errorf("second page: %+v", rest)
	}

	// Watched again: it moves up, still one line.
	st.SetPlayed(ctx, owner, map[string]string{"movie/tmdb/949": id(1)}, true, now.Add(time.Minute))
	if h := list("/api/v1/titles/history"); len(h.Items) != 3 || h.Items[0].ID != "title_movie_tmdb_949" {
		t.Errorf("watched again: %+v", h)
	}

	// Its only parameters are a page's.
	if code := get(t, srv, "/api/v1/titles/history?sort=name", nil); code != 400 {
		t.Errorf("an unknown parameter: %d", code)
	}
}
