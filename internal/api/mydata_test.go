package api_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

func TestExportMyData(t *testing.T) {
	idp := newFakeIdP(t)
	var st *store.Store
	srv, _ := newServerWith(t, options{provider: idp.provider(), store: &st})

	if code, body := post(t, srv, "/api/v1/me/export", `{}`); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Fatalf("export without a fresh login: %d %s", code, body)
	}
	stepUp(t, srv, idp, subject, time.Now())
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+ownerID(t, srv), `{"kidsTitles":true}`); code != 200 {
		t.Fatalf("settings: %d %s", code, body)
	}

	// A wish that came is in it too.
	ctx := context.Background()
	if err := st.AddWish(ctx, ownerID(t, srv), "movie/tmdb/949"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ArriveWish(ctx, "movie/tmdb/949"); err != nil {
		t.Fatal(err)
	}

	// What the profile did with titles: one half watched, one watched and
	// a favorite, tracks chosen, a series taken out of Continue Watching.
	owner := ownerID(t, srv)
	at := time.Date(2026, 11, 20, 20, 0, 0, 0, time.UTC)
	st.RecordPlay(ctx, owner, "movie/tmdb/14160", "", 1_800_000, false, at)
	st.SetPlayed(ctx, owner, map[string]string{"movie/tmdb/680": ""}, true, at)
	st.SetFavorite(ctx, owner, "movie/tmdb/680", "", true, at)
	st.SetTitleAudio(ctx, owner, "series/tmdb/1399", "fr")
	st.SetTitleSubtitles(ctx, owner, "series/tmdb/1399", "")
	st.DismissContinue(ctx, owner, store.TitleRef{Kind: "series", Source: "tmdb", ID: "70523"}, at)
	// A playback event, its History page's line.
	st.StreamEvent(ctx, owner, "play_e", "movie/tmdb/14160", "i2", 60_000, at)
	// A download's playback, kept for its late reports.
	acct, _ := st.AccountBySubject(ctx, subject)
	st.AddDownloadPlay(ctx, store.DownloadPlay{ID: "play_" + strings.Repeat("a", 26), AccountID: acct.ID, ProfileID: owner,
		Title: "movie/tmdb/949", ItemID: "i1", CopyID: "v1", ETag: "e1", Method: "direct", DurationMs: 1000, PlayedAt: at}, 0)
	// One of a paired server's copy, its pairing since ended.
	st.AddDownloadPlay(ctx, store.DownloadPlay{ID: "play_" + strings.Repeat("b", 26), AccountID: acct.ID, ProfileID: owner,
		Title: "movie/tmdb/680", CopyID: "v2", ETag: "e2", Method: "transcode", DurationMs: 1000, PlayedAt: at.Add(-time.Hour),
		Peer: "p1", Remote: "r1"}, 0)

	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/me/export", strings.NewReader("{}"))
	req.Header.Set("Remote-User", subject)
	req.Header.Set("Content-Type", "application/json")
	res, err := client(srv, subject).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	body := string(b)
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("export: %d %s", res.StatusCode, res.Header.Get("Content-Disposition"))
	}
	for _, want := range []string{`"account":{"id":"acct_`, `"owner":true`, `"titles":[`, `"sessions":[{`,
		`"kidsTitles":true`, `"wishesArrived":{"movie/tmdb/949":"`,
		`"title":"movie/tmdb/14160","positionMs":1800000`, `"title":"movie/tmdb/680"`, `"favorite":true`, `"played":true`,
		`"series/tmdb/1399":{"audio":"fr","subtitles":""}`, `"series/tmdb/70523":"2026-11-20T20:00:00Z"`,
		`"downloads":[{"id":"play_aaaaaaaaaaaaaaaaaaaaaaaaaa","title":"movie/tmdb/949","item":"item_i1","versionId":"v1","etag":"e1","method":"direct","playedAt":"2026-11-20T20:00:00Z"},` +
			`{"id":"play_bbbbbbbbbbbbbbbbbbbbbbbbbb","title":"movie/tmdb/680","pairedServer":"Paired server","versionId":"v2","etag":"e2","method":"transcode","playedAt":"2026-11-20T19:00:00Z"}]`,
		`"playbacks":[{"title":"movie/tmdb/14160","item":"item_i2","at":"2026-11-20T20:00:00Z"}]`,
		`"maxDownloads":0,"downloadsPerDay":0,"downloadKbps":0`,
		// When the account's downloads started (account data, rule 58).
		`"downloadStarts":["2026-11-20T19:00:00Z","2026-11-20T20:00:00Z"]`} {
		if !strings.Contains(body, want) {
			t.Errorf("export lacks %s: %s", want, body)
		}
	}
	// The profile's titles are its history: no watch history beside them.
	if strings.Contains(body, "watchHistory") {
		t.Errorf("export has a watch history: %s", body)
	}
	// Never secrets (rule 75).
	for _, secret := range []string{token, "pin_hash", "of-test"} {
		if strings.Contains(body, secret) {
			t.Errorf("export contains %q", secret)
		}
	}
}

func TestDeleteAccount(t *testing.T) {
	idp := newFakeIdP(t)
	srv, _ := newServerWith(t, options{provider: idp.provider()})

	// Another profile can't delete the account.
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	partner := between(body, `"id":"`, `"`)
	post(t, srv, "/api/v1/profiles/"+partner+"/activate", `{}`)
	if code, _ := put(t, srv, "DELETE", "/api/v1/me", ""); code != 403 {
		t.Errorf("non-owner deleted the account: %d", code)
	}
	post(t, srv, "/api/v1/profiles/"+ownerID(t, srv)+"/activate", `{}`)

	if code, body := put(t, srv, "DELETE", "/api/v1/me", ""); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Fatalf("delete without a fresh login: %d %s", code, body)
	}
	var before struct{ AccountID string }
	get(t, srv, "/api/v1/me", &before)
	acctID := before.AccountID
	stepUp(t, srv, idp, subject, time.Now())
	code, body := put(t, srv, "DELETE", "/api/v1/me", "")
	if code != 204 {
		t.Fatalf("delete: %d %s", code, body)
	}
	// Gone: the next visit starts a new account, nothing of the old one.
	var me struct{ AccountID string }
	if code := get(t, srv, "/api/v1/me", &me); code != 200 || me.AccountID == "" || me.AccountID == acctID {
		t.Errorf("after deletion: %d %+v", code, me)
	}
}

func between(s, start, end string) string {
	_, after, ok := strings.Cut(s, start)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(after, end)
	return v
}

// Someone on another profile doesn't know the account's login: their own
// data needs only their own PIN, if they set one.
func TestExportFromAnotherProfile(t *testing.T) {
	idp := newFakeIdP(t)
	srv, _ := newServerWith(t, options{provider: idp.provider()})
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	partner := between(body, `"id":"`, `"`)
	post(t, srv, "/api/v1/profiles/"+partner+"/activate", `{}`)

	code, body := post(t, srv, "/api/v1/me/export", `{}`)
	if code != 200 || strings.Contains(body, `"account"`) || strings.Contains(body, `"name":"Main"`) ||
		!strings.Contains(body, `"name":"Partner"`) {
		t.Fatalf("export of an unprotected profile: %d %s", code, body)
	}

	if code, body := put(t, srv, "PUT", "/api/v1/profiles/"+partner+"/pin", `{"pin":"2580"}`); code != 204 {
		t.Fatalf("partner sets a PIN: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/me/export", `{}`); code != 403 || !strings.Contains(body, "pin-required") {
		t.Errorf("without the PIN: %d %s", code, body)
	}
	if code, _ := post(t, srv, "/api/v1/me/export", `{"pin":"2580"}`); code != 200 {
		t.Errorf("with the PIN: %d", code)
	}
}

func TestKidsCantExport(t *testing.T) {
	srv, _ := newServer(t)
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":0}`)
	kid := between(body, `"id":"`, `"`)
	post(t, srv, "/api/v1/profiles/"+kid+"/activate", `{}`)
	if code, body := post(t, srv, "/api/v1/me/export", `{}`); code != 403 || !strings.Contains(body, "owner-only") {
		t.Errorf("kids export: %d %s", code, body)
	}
}
