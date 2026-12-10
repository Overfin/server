package admin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// wishKey makes a wishes key and turns wishes to the app.
func wishKey(t *testing.T, p *Panel, b *browser) (*browser, map[string]string) {
	t.Helper()
	p.Features.(*memFeatures).f.Wishes.To = config.WishesToOvertide
	rec := b.do("POST", "/admin/api/apps", `{"name":"Overtide","scopes":["wishes","availability"]}`, nil)
	var made struct{ Key string }
	if json.Unmarshal(rec.Body.Bytes(), &made); rec.Code != 201 {
		t.Fatalf("key: %d %s", rec.Code, rec.Body)
	}
	return &browser{h: b.h, cookies: map[string]string{}}, map[string]string{"Authorization": "Bearer " + made.Key}
}

// A status whose state can't be kept answers 500 and spends no turn: the
// turns and the state are written together.
func TestStatusAllOrNothing(t *testing.T) {
	ctx := context.Background()
	p, _ := newPanel(t)
	box, _ := seal.New(bytes.Repeat([]byte{3}, 32))
	path := storetest.Path(t)
	db, err := store.Open(ctx, path, box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	p.Store = db
	b := &browser{h: p.Handler(), cookies: map[string]string{}}
	signIn(t, b)
	_, ann, _ := db.CreateAccount(ctx, "subject-ann", store.NewOwner{Name: "Ann"})
	db.AddWish(ctx, ann.ID, "movie/tmdb/1")
	app, auth := wishKey(t, p, b)

	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER failing BEFORE INSERT ON wish_states BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	rec := app.do("POST", "/apps/v1/wishes/status", `{"kind":"movie","tmdbId":"1","state":"downloading"}`, auth)
	if rec.Code != 500 {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
	turns, _ := db.WishTurns(ctx)
	if len(turns) != 0 {
		t.Errorf("answered 500, the state not kept, yet turns were spent: %+v", turns)
	}
}
