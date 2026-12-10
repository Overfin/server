package admin

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/store"
)

// A title fetched spends the turns of the accounts whose wish was offered
// only: not one whose only wisher's wishing is off, nor one whose only
// wisher can no longer see it.
func TestFetchedSpendsOfferedTurnsOnly(t *testing.T) {
	ctx := context.Background()
	p, b, db, _ := signedInPanel(t)
	annAcc, ann, _ := db.CreateAccount(ctx, "subject-ann", store.NewOwner{Name: "Ann"})
	bobAcc, bob, _ := db.CreateAccount(ctx, "subject-bob", store.NewOwner{Name: "Bob"})
	carolAcc, carol, _ := db.CreateAccount(ctx, "subject-carol", store.NewOwner{Name: "Carol"})
	for _, pr := range []string{ann.ID, bob.ID, carol.ID} {
		db.AddWish(ctx, pr, "movie/tmdb/2")
	}
	db.SetWishesOff(ctx, ann.ID, true)
	p.VisibleWishes = func(_ context.Context, all []store.Wish) ([]store.Wish, error) {
		var out []store.Wish
		for _, w := range all {
			if w.ProfileID != carol.ID {
				out = append(out, w)
			}
		}
		return out, nil
	}
	p.Features.(*memFeatures).f.Wishes.To = config.WishesToOvertide
	rec := b.do("POST", "/admin/api/apps", `{"name":"Overtide","scopes":["wishes"]}`, nil)
	var made struct{ Key string }
	if json.Unmarshal(rec.Body.Bytes(), &made); rec.Code != 201 {
		t.Fatalf("key: %d %s", rec.Code, rec.Body)
	}
	app := &browser{h: b.h, cookies: map[string]string{}}
	auth := map[string]string{"Authorization": "Bearer " + made.Key}
	if rec := app.do("POST", "/apps/v1/wishes/status", `{"kind":"movie","tmdbId":"2","state":"downloading"}`, auth); rec.Code != 204 {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
	turns, _ := db.WishTurns(ctx)
	if _, ok := turns[bobAcc.ID]; !ok {
		t.Errorf("Bob's turn not spent: %+v", turns)
	}
	if _, ok := turns[annAcc.ID]; ok {
		t.Errorf("Ann's turn spent, her wishing off: %+v", turns[annAcc.ID])
	}
	if _, ok := turns[carolAcc.ID]; ok {
		t.Errorf("Carol's turn spent, the title hidden from her: %+v", turns[carolAcc.ID])
	}
}
