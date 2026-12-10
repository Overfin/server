package admin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// An app key, made in the panel, shown once; with it, an app reads totals
// per title, nothing per person; revoked, it's refused.
func TestApps(t *testing.T) {
	ctx := context.Background()
	p, b, db, _ := signedInPanel(t)
	acct, prof, _ := db.CreateAccount(ctx, "person-1", store.NewOwner{Name: "Main"})
	db.PutCatalog(ctx, []store.CatalogItem{{ID: strings.Repeat("0", 31) + "a", Kind: "movie", Name: "Heat", SortName: "h", TMDB: "949", IMDb: "tt0113277"}}, 1)
	db.RefreshTitleKeys(ctx)
	for range 3 {
		db.RecordPlay(ctx, prof.ID, "movie/tmdb/949", "", 0, true, time.Date(2026, 10, 20, 21, 0, 0, 0, time.UTC))
	}
	// The same person keeps it as a favorite on two profiles.
	kid, err := db.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Kid", Kind: "standard"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	db.SetFavorite(ctx, prof.ID, "movie/tmdb/949", "", true, time.Date(2026, 10, 20, 21, 2, 0, 0, time.UTC))
	db.SetFavorite(ctx, kid.ID, "movie/tmdb/949", "", true, time.Date(2026, 10, 20, 21, 2, 0, 0, time.UTC))

	rec := b.do("POST", "/admin/api/apps", `{"name":"Stewarr","scope":"watch-stats"}`, nil)
	var made struct{ ID, Key string }
	json.Unmarshal(rec.Body.Bytes(), &made)
	if rec.Code != 201 || !strings.HasPrefix(made.Key, "ofapp_") {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if list := b.do("GET", "/admin/api/apps", "", nil).Body.String(); strings.Contains(list, made.Key) || !strings.Contains(list, "Stewarr") {
		t.Errorf("the key shown again: %s", list)
	}

	app := &browser{h: b.h, cookies: map[string]string{}} // no admin session
	rec = app.do("GET", "/apps/v1/watch-stats", "", map[string]string{"Authorization": "Bearer " + made.Key})
	var stats struct {
		Titles []struct {
			Kind, TmdbId, ImdbId, LastPlayed, ChangedAt string
			Plays, Viewers, Favorites                   int
		}
	}
	json.Unmarshal(rec.Body.Bytes(), &stats)
	// One viewer: the title and its totals, never who (rule 85).
	if rec.Code != 200 || len(stats.Titles) != 1 || stats.Titles[0].Viewers != 1 || stats.Titles[0].Plays != 3 || stats.Titles[0].Favorites != 2 {
		t.Errorf("stats, one viewer: %d %s", rec.Code, rec.Body)
	}
	// A second account watches it: the totals grow, the time it changed
	// only by its day.
	_, prof2, _ := db.CreateAccount(ctx, "person-2", store.NewOwner{Name: "Other"})
	db.RecordPlay(ctx, prof2.ID, "movie/tmdb/949", "", 0, true, time.Date(2026, 10, 19, 21, 0, 0, 0, time.UTC))
	// Statistics are kept a minute: asked again at once, the same.
	if rec := app.do("GET", "/apps/v1/watch-stats", "", map[string]string{"Authorization": "Bearer " + made.Key}); !strings.Contains(rec.Body.String(), `"viewers":1`) {
		t.Errorf("stats within the minute: %s", rec.Body)
	}
	later := time.Now().Add(61 * time.Second)
	p.now = func() time.Time { return later }
	rec = app.do("GET", "/apps/v1/watch-stats", "", map[string]string{"Authorization": "Bearer " + made.Key})
	stats.Titles = nil
	json.Unmarshal(rec.Body.Bytes(), &stats)
	if rec.Code != 200 || len(stats.Titles) != 1 || stats.Titles[0].TmdbId != "949" || stats.Titles[0].ImdbId != "tt0113277" ||
		stats.Titles[0].Plays != 4 || stats.Titles[0].Viewers != 2 || stats.Titles[0].Favorites != 2 ||
		stats.Titles[0].LastPlayed != "2026-10-20" || stats.Titles[0].ChangedAt != "2026-10-20T00:00:00Z" {
		t.Errorf("stats, two viewers: %d %s", rec.Code, rec.Body)
	}
	// since is compared by the day: later that day still lists it, the
	// next day doesn't.
	for since, want := range map[string]int{"2026-10-20T23:59:00Z": 1, "2026-10-21T00:00:00Z": 0} {
		rec = app.do("GET", "/apps/v1/watch-stats?since="+since, "", map[string]string{"Authorization": "Bearer " + made.Key})
		stats.Titles = nil
		if json.Unmarshal(rec.Body.Bytes(), &stats); len(stats.Titles) != want {
			t.Errorf("since %s: %s", since, rec.Body)
		}
	}
	if strings.Contains(rec.Body.String(), prof.ID) || strings.Contains(rec.Body.String(), "person-1") {
		t.Errorf("someone named: %s", rec.Body)
	}
	for _, bad := range []string{"", "Bearer nope", "Bearer ofapp_wrong", made.Key} {
		if rec := app.do("GET", "/apps/v1/watch-stats", "", map[string]string{"Authorization": bad}); rec.Code != 401 {
			t.Errorf("%q: %d", bad, rec.Code)
		}
	}
	if rec := app.do("GET", "/apps/v1/watch-stats?since=yesterday", "", map[string]string{"Authorization": "Bearer " + made.Key}); rec.Code != 400 {
		t.Errorf("bad since: %d", rec.Code)
	}
	if rec := b.do("DELETE", "/admin/api/apps/"+made.ID, "", nil); rec.Code != 204 {
		t.Fatalf("revoke: %d", rec.Code)
	}
	if rec := b.do("DELETE", "/admin/api/apps/"+made.ID, "", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), `"detail":"No such app key"`) {
		t.Errorf("revoked twice: %d %s", rec.Code, rec.Body)
	}
	if rec := app.do("GET", "/apps/v1/watch-stats", "", map[string]string{"Authorization": "Bearer " + made.Key}); rec.Code != 401 {
		t.Errorf("revoked: %d", rec.Code)
	}
	if rec := b.do("POST", "/admin/api/apps", `{"name":"x","scope":"everything"}`, nil); rec.Code != 400 {
		t.Errorf("unknown scope: %d", rec.Code)
	}
	// Its name is plain text, as any name the panel keeps.
	for _, name := range []string{`<b>Tide</b>`, "Tide\u202e", "Tide\u0007"} {
		if rec := b.do("POST", "/admin/api/apps", `{"name":"`+name+`","scope":"watch-stats"}`, nil); rec.Code != 400 {
			t.Errorf("name %q: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := b.do("POST", "/admin/api/apps", `{"name":"  Over   tide ","scope":"watch-stats"}`, nil); rec.Code != 201 ||
		!strings.Contains(rec.Body.String(), `"name":"Over tide"`) {
		t.Errorf("spaces tidied: %d %s", rec.Code, rec.Body)
	}
}

// Each app key has its own calls a minute; the next minute starts again.
func TestAppLimiter(t *testing.T) {
	var l appLimiter
	now := time.Now()
	for i := range appCallsPerMinute {
		if !l.allow("a", now) {
			t.Fatalf("call %d refused", i)
		}
	}
	if l.allow("a", now) {
		t.Error("one call too many")
	}
	if !l.allow("b", now) {
		t.Error("another key refused")
	}
	if !l.allow("a", now.Add(time.Minute)) {
		t.Error("the next minute refused")
	}
}
