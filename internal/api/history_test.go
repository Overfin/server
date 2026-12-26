package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// The History page: each playback of 15 seconds at least is an event, the
// last watched first, page after page; marking watched by hand makes
// none; one, or all, can be removed, and that changes nothing else; a
// kids profile can't remove any; clearing the history removes them too.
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

	type events struct {
		Items []struct {
			ID     string
			At     string
			Linked bool
			Title  struct{ ID string }
		}
		NextCursor string
	}
	list := func(path string) events {
		t.Helper()
		var out events
		if code := get(t, srv, path, &out); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		return out
	}
	titles := func(e events) []string {
		var out []string
		for _, it := range e.Items {
			out = append(out, it.Title.ID)
		}
		return out
	}
	if h := list("/api/v1/me/playbacks"); len(h.Items) != 0 {
		t.Fatalf("nothing played yet: %+v", h)
	}

	// Marked watched by hand: no event.
	now := time.Now().Truncate(time.Second)
	st.SetPlayed(ctx, owner, map[string]string{"movie/tmdb/949": id(1)}, true, now)
	if h := list("/api/v1/me/playbacks"); len(h.Items) != 0 {
		t.Fatalf("a hand mark: %+v", h)
	}

	// Playbacks: under 15 seconds, none; Heat twice, two events; a
	// playback reporting again is the same event, at its last report.
	st.StreamEvent(ctx, owner, "play_a", "movie/tmdb/949", id(1), 14_000, now.Add(-5*time.Hour))
	st.StreamEvent(ctx, owner, "play_b", "movie/tmdb/949", id(1), 20_000, now.Add(-4*time.Hour))
	st.StreamEvent(ctx, owner, "play_c", "series/tmdb/70523/s1/e1", id(11), 60_000, now.Add(-3*time.Hour))
	st.StreamEvent(ctx, owner, "play_d", "series/tmdb/70523/s1/e2", id(12), 60_000, now.Add(-3*time.Hour))
	st.StreamEvent(ctx, owner, "play_d", "series/tmdb/70523/s1/e2", id(12), 120_000, now.Add(-2*time.Hour))
	st.StreamEvent(ctx, owner, "play_e", "movie/tmdb/949", id(1), 30_000, now.Add(-time.Hour))
	h := list("/api/v1/me/playbacks")
	want := []string{"title_movie_tmdb_949", "title_series_tmdb_70523_s1_e2", "title_series_tmdb_70523_s1_e1", "title_movie_tmdb_949"}
	if got := titles(h); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events: %v, want %v", got, want)
	}
	if h.Items[1].At != now.Add(-2*time.Hour).UTC().Format(time.RFC3339) || !h.Items[0].Linked {
		t.Errorf("a line: %+v", h.Items[1])
	}

	// Page after page, a removal in between skipping none.
	first := list("/api/v1/me/playbacks?limit=2")
	if len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first page: %+v", first)
	}
	if code, body := put(t, srv, "DELETE", "/api/v1/me/playbacks/"+first.Items[0].ID, ""); code != http.StatusNoContent {
		t.Fatalf("removing one: %d %s", code, body)
	}
	rest := list("/api/v1/me/playbacks?limit=2&cursor=" + first.NextCursor)
	if got := titles(rest); fmt.Sprint(got) != fmt.Sprint(want[2:]) || rest.NextCursor != "" {
		t.Errorf("second page: %v %q", got, rest.NextCursor)
	}
	if code, _ := put(t, srv, "DELETE", "/api/v1/me/playbacks/"+first.Items[0].ID, ""); code != http.StatusNotFound {
		t.Errorf("removed already: %d", code)
	}
	if code, _ := put(t, srv, "DELETE", "/api/v1/me/playbacks/nonsense", ""); code != http.StatusNotFound {
		t.Errorf("no such event: %d", code)
	}
	// Removing changes nothing else: Heat is still watched.
	if s, _ := st.PersonalStates(ctx, owner, []string{"movie/tmdb/949"}); !s["movie/tmdb/949"].Played {
		t.Errorf("Heat after removing its event: %+v", s)
	}

	// A kids profile can remove none.
	acct, _ := st.AccountBySubject(ctx, subject)
	ten := 10
	kid, err := st.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Kid", Kind: "kids", MaxAge: &ten}, 5)
	if err != nil {
		t.Fatal(err)
	}
	st.StreamEvent(ctx, kid.ID, "play_k", "movie/tmdb/949", id(1), 60_000, now)
	kids := kidsSession(t, p, acct.ID, kid.ID)
	if code, body := send(t, kids, srv, subject, "GET", "/api/v1/me/playbacks", ""); code != 200 || !strings.Contains(body, "title_movie_tmdb_949") {
		t.Fatalf("a kid's events: %d %s", code, body)
	}
	for _, path := range []string{"/api/v1/me/playbacks", "/api/v1/me/playbacks/event_1"} {
		if code, _ := send(t, kids, srv, subject, "DELETE", path, ""); code != http.StatusForbidden {
			t.Errorf("a kid removing %s: %d", path, code)
		}
	}

	// All at once: the events only.
	if code, _ := put(t, srv, "DELETE", "/api/v1/me/playbacks", ""); code != http.StatusNoContent {
		t.Fatalf("removing all: %d", code)
	}
	if h := list("/api/v1/me/playbacks"); len(h.Items) != 0 {
		t.Errorf("after removing all: %+v", h)
	}
	if s, _ := st.PersonalStates(ctx, owner, []string{"movie/tmdb/949"}); !s["movie/tmdb/949"].Played {
		t.Errorf("Heat after removing all: %+v", s)
	}

	// Clearing the history removes them too.
	st.StreamEvent(ctx, owner, "play_f", "movie/tmdb/949", id(1), 60_000, now)
	if code, _ := put(t, srv, "DELETE", "/api/v1/me/history", ""); code != http.StatusNoContent {
		t.Fatalf("clearing: %d", code)
	}
	if h := list("/api/v1/me/playbacks"); len(h.Items) != 0 {
		t.Errorf("after clearing the history: %+v", h)
	}

	// Its only parameters are a page's.
	if code := get(t, srv, "/api/v1/me/playbacks?sort=name", nil); code != 400 {
		t.Errorf("an unknown parameter: %d", code)
	}
}
