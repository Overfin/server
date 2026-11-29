package admin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/store"
)

// Only the wishes offered now count: not those of a profile whose wishing
// is off, nor those a profile can no longer see. The app gets none of
// them, can't say anything of them (the answer is the one for a title no
// one wishes), and the valuation doesn't count them.
func TestOnlyActiveWishes(t *testing.T) {
	ctx := context.Background()
	p, b, db, _ := signedInPanel(t)
	_, ann, _ := db.CreateAccount(ctx, "subject-ann", store.NewOwner{Name: "Ann"})
	_, bob, _ := db.CreateAccount(ctx, "subject-bob", store.NewOwner{Name: "Bob"})
	db.AddWish(ctx, ann.ID, "movie/tmdb/1")
	db.AddWish(ctx, bob.ID, "movie/tmdb/2")
	db.AddWish(ctx, bob.ID, "movie/tmdb/3")
	// Bob can no longer see film 3.
	p.VisibleWishes = func(_ context.Context, all []store.Wish) ([]store.Wish, error) {
		var out []store.Wish
		for _, w := range all {
			if w.Title != "movie/tmdb/3" {
				out = append(out, w)
			}
		}
		return out, nil
	}
	db.SetWishesOff(ctx, ann.ID, true)
	p.Features.(*memFeatures).f.Wishes.To = config.WishesToOvertide

	rec := b.do("POST", "/admin/api/apps", `{"name":"Overtide","scopes":["wishes"]}`, nil)
	var made struct{ Key string }
	if json.Unmarshal(rec.Body.Bytes(), &made); rec.Code != 201 {
		t.Fatalf("key: %d %s", rec.Code, rec.Body)
	}
	app := &browser{h: b.h, cookies: map[string]string{}}
	auth := map[string]string{"Authorization": "Bearer " + made.Key}
	rec = app.do("GET", "/apps/v1/wishes", "", auth)
	var page appWishesPage
	if json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != 200 || len(page.Titles) != 1 || page.Titles[0].TmdbId != "2" {
		t.Fatalf("listed: %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]int{
		`{"kind":"movie","tmdbId":"1","state":"downloading"}`: 404, // Ann's wishing is off
		`{"kind":"movie","tmdbId":"3","state":"waiting"}`:     404, // Bob can't see it
		`{"kind":"movie","tmdbId":"2","state":"downloading"}`: 204,
	} {
		if rec := app.do("POST", "/apps/v1/wishes/status", body, auth); rec.Code != want {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	states, _ := db.WishStates(ctx)
	if len(states) != 1 || states["movie/tmdb/2"].State != store.WishDownloading {
		t.Errorf("states: %+v", states)
	}

	// The valuation counts Ann's (off, but hers to switch back on) and
	// Bob's film 2, not film 3.
	f, err := db.ValuationFacts(ctx, time.Now(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.uncountHiddenWishes(ctx, f); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range f.Requests {
		got = append(got, r.Title)
	}
	if strings.Join(got, " ") != "movie/tmdb/1 movie/tmdb/2" && strings.Join(got, " ") != "movie/tmdb/2 movie/tmdb/1" {
		t.Errorf("counted: %v", got)
	}
}
