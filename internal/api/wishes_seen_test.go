package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/store"
)

// aFilmToWish keeps a film no library has, out already: one to wish for.
func aFilmToWish(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: "100"}, nil, "2024-01-01", "2024-03-01", time.Now())
	film, _ := json.Marshal(store.TitleDetails{})
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "100", Name: "Pas ici"}, film, time.Now())
}

// A title's state is one for everyone who wished it, but a profile sees
// only a state the fetcher gave after its own wish: one from before says
// someone else wished for it (rule 72), so it shows as waiting.
func TestWishStateOnlyAfterTheProfilesOwnWish(t *testing.T) {
	var st *store.Store
	var path string
	srv, _ := newServerWith(t, options{store: &st, wishes: true, dbPath: &path})
	ctx := context.Background()
	aFilmToWish(t, st)
	stateOf := func() string {
		t.Helper()
		var out wishlistOut
		if code := get(t, srv, "/api/v1/me/wishlist", &out); code != 200 || len(out.Items) != 1 {
			t.Fatalf("list: %d %+v", code, out)
		}
		return out.Items[0].State
	}
	if code, body := put(t, srv, "PUT", "/api/v1/me/wishlist/title_movie_tmdb_100", ""); code != 204 {
		t.Fatalf("wish: %d %s", code, body)
	}
	st.SetWishState(ctx, store.WishState{Title: "movie/tmdb/100", State: store.WishDownloading})
	// The owner's wish was two hours ago, the state an hour ago.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE wishes SET added_at = added_at - 7200`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE wish_states SET updated_at = updated_at - 3600`); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(); got != "downloading" {
		t.Fatalf("the owner's own wish: %s", got)
	}

	// Another profile wishes for it now: what was said before is not its.
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	if code != 201 {
		t.Fatalf("partner: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}
	if code, body := put(t, srv, "PUT", "/api/v1/me/wishlist/title_movie_tmdb_100", ""); code != 204 {
		t.Fatalf("partner's wish: %d %s", code, body)
	}
	if got := stateOf(); got != "waiting" {
		t.Errorf("a state from before the partner's wish: %s", got)
	}
	// What the fetcher says from now on is everyone's.
	st.SetWishState(ctx, store.WishState{Title: "movie/tmdb/100", State: store.WishNotFound})
	if got := stateOf(); got != "notFound" {
		t.Errorf("a state since the partner's wish: %s", got)
	}
}

// A wish its profile can no longer see (limited to some libraries since)
// stays on its wishlist but waits: it isn't among the wishes handed to a
// fetcher, until it's visible again.
func TestWishesAProfileCantSeeWait(t *testing.T) {
	var st *store.Store
	var lib api.Library
	srv, _ := newServerWith(t, options{store: &st, wishes: true, library: &lib})
	ctx := context.Background()
	aFilmToWish(t, st)
	if code, body := put(t, srv, "PUT", "/api/v1/me/wishlist/title_movie_tmdb_100", ""); code != 204 {
		t.Fatalf("wish: %d %s", code, body)
	}
	all, err := st.AllWishes(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("wishes: %+v %v", all, err)
	}
	visible := func() int {
		t.Helper()
		got, err := lib.VisibleWishes(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if n := visible(); n != 1 {
		t.Fatalf("visible: %d", n)
	}
	w := all[0]
	// Limited to a library: a title no library has is hidden from it.
	if err := st.SetProfileLimits(ctx, w.AccountID, w.ProfileID, store.ProfileLimits{SetLibraries: true, Libraries: []string{"lib"}, SetTags: true, BlockedTags: nil}); err != nil {
		t.Fatal(err)
	}
	if n := visible(); n != 0 {
		t.Errorf("a wish the profile can't see handed on: %d", n)
	}
	if kept, _ := st.Wishes(ctx, w.ProfileID); len(kept) != 1 {
		t.Errorf("the wish itself went: %+v", kept)
	}
	if err := st.SetProfileLimits(ctx, w.AccountID, w.ProfileID, store.ProfileLimits{SetLibraries: true, Libraries: nil, SetTags: true, BlockedTags: nil}); err != nil {
		t.Fatal(err)
	}
	if n := visible(); n != 1 {
		t.Errorf("visible again: %d", n)
	}
}
