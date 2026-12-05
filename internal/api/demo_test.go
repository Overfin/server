package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// demoSend sends a JSON request as browser b, from the site.
func demoSend(t *testing.T, b *http.Client, srv *httptest.Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, srv.URL+path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	data, _ := io.ReadAll(res.Body)
	json.Unmarshal(data, &out)
	return res.StatusCode, out
}

// In demo mode (site.demo), what would change the demo for the visitors
// who share its account is refused, even just after confirming the login:
// the password (signed in, chosen at sign-in, or by a reset link, and no
// link is sent), deleting the account, profiles and their PINs, the
// account's language, signing other devices out. The rest works: a
// profile's own theme and languages, the wishlist, though no wish goes
// anywhere; /me says it's a demo.
func TestDemoMode(t *testing.T) {
	box := &mailbox{}
	var st *store.Store
	var m *api.Managed
	srv, _ := newServerWith(t, options{managed: true, mailbox: box, store: &st, signIn: &m, freshFor: time.Minute, demo: true})
	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "ann@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)

	b := newBrowser(srv)
	if c, out := signinPost(t, b, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"})); c != 200 {
		t.Fatalf("signing in: %d %v", c, out)
	}
	if c, out := signinPost(t, b, srv, "/api/v1/me", map[string]any{}); c != 200 && c != 201 {
		t.Fatalf("creating the account: %d %v", c, out)
	}
	c, me := demoSend(t, b, srv, "GET", "/api/v1/me", nil)
	if c != 200 || me["demo"] != true {
		t.Fatalf("/me: %d %v", c, me)
	}
	if offers, _ := me["offers"].(map[string]any); offers["wishes"] != true {
		t.Errorf("no wishlist offered: %v", me["offers"])
	}
	owner := me["activeProfile"].(map[string]any)["id"].(string)
	account, _ := st.AccountBySubject(ctx, ann.Subject)
	age := 10
	kid, err := st.AddProfile(ctx, account.ID, store.NewProfile{Name: "Kids-demo", Kind: "kids", MaxAge: &age}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Just confirmed it's them: only demo mode stands in the way.
	if c, out := signinPost(t, b, srv, "/api/v1/signin", map[string]any{"password": "a long password 1", "fresh": true}); c != 200 {
		t.Fatalf("the step-up: %d %v", c, out)
	}

	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"PUT", "/api/v1/me/password", map[string]string{"password": "another long password 2"}},
		{"DELETE", "/api/v1/me", nil},
		{"PATCH", "/api/v1/me", map[string]string{"language": "en-US"}},
		{"POST", "/api/v1/profiles", map[string]any{"name": "Visitor"}},
		{"PATCH", "/api/v1/profiles/" + kid.ID, map[string]any{"name": "Renamed"}},
		{"PATCH", "/api/v1/profiles/" + owner, map[string]any{"name": "Renamed"}},
		{"DELETE", "/api/v1/profiles/" + kid.ID, nil},
		{"PUT", "/api/v1/profiles/" + owner + "/pin", map[string]string{"pin": "1234"}},
		{"DELETE", "/api/v1/profiles/" + owner + "/pin", nil},
		{"PUT", "/api/v1/profiles/" + kid.ID + "/wishing", map[string]bool{"wishing": false}},
		{"DELETE", "/api/v1/sessions", nil},
		{"DELETE", "/api/v1/sessions/sess_other", nil},
	} {
		if c, out := demoSend(t, b, srv, r.method, r.path, r.body); c != 403 || out["type"] != "demo-mode" {
			t.Errorf("%s %s: %d %v", r.method, r.path, c, out)
		}
	}
	if _, err := st.AccountBySubject(ctx, ann.Subject); err != nil {
		t.Errorf("the account is gone: %v", err)
	}
	if list, _ := st.Profiles(ctx, account.ID); len(list) != 2 {
		t.Errorf("profiles: %d", len(list))
	}

	// A profile's own look and languages, and the wishlist: as always.
	if c, out := demoSend(t, b, srv, "PATCH", "/api/v1/profiles/"+owner, map[string]any{"theme": "light", "subtitleLanguage": "fr"}); c != 200 {
		t.Errorf("own theme and subtitles: %d %v", c, out)
	}
	if c, out := demoSend(t, b, srv, "GET", "/api/v1/me/wishlist", nil); c != 200 {
		t.Errorf("the wishlist: %d %v", c, out)
	}

	// The password, every other way: refused, and no reset link is sent.
	if c, out := signinPost(t, b, srv, "/api/v1/reset", checked(t, srv, map[string]any{"email": "ann@example.org"})); c != 200 || out["sent"] != true {
		t.Errorf("asking a reset link: %d %v", c, out)
	}
	m.Wait()
	if len(box.all()) != 0 {
		t.Errorf("a reset link went out: %+v", box.all())
	}
	if c, out := signinPost(t, newBrowser(srv), srv, "/api/v1/reset/password", map[string]any{"link": "anything", "password": "a new one, 2026"}); c != 403 || out["type"] != "demo-mode" {
		t.Errorf("a reset link: %d %v", c, out)
	}
	st.SetMustChange(ctx, ann.Subject, true)
	if c, out := signinPost(t, b, srv, "/api/v1/signin/password", map[string]any{"password": "my own one, 2026", "return": "/"}); c != 403 || out["type"] != "demo-mode" {
		t.Errorf("choosing one's password: %d %v", c, out)
	}
	st.SetMustChange(ctx, ann.Subject, false)
	if u, _ := st.UserByEmail(ctx, "ann@example.org"); !password.Check(u.PasswordHash, "a long password 1") {
		t.Error("the password changed")
	}
}

// A demo's shared account (site.demo_email, site.demo_password) fills the
// sign-in page's fields, escaped; the page asking a signed-in person to
// confirm it's them doesn't get them, and without them the fields are
// empty.
func TestDemoSignInFilled(t *testing.T) {
	var st *store.Store
	var m *api.Managed
	srv, _ := newServerWith(t, options{managed: true, store: &st, signIn: &m, demo: true})
	b := newBrowser(srv)
	if _, body := openPage(t, b, srv, "/signin"); strings.Contains(body, `id="email" type="email" autocomplete="username" required autofocus value=`) ||
		strings.Contains(body, `required value=`) {
		t.Errorf("filled without an account set: %s", body)
	}
	m.DemoEmail, m.DemoPassword = "demo@example.org", `Demo-"pass"<1>`
	_, body := openPage(t, b, srv, "/signin")
	if !strings.Contains(body, `value="demo@example.org"`) || !strings.Contains(body, `value="Demo-&#34;pass&#34;&lt;1&gt;"`) {
		t.Errorf("sign-in page not filled: %s", body)
	}

	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "demo@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)
	if c, out := signinPost(t, b, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "demo@example.org", "password": "a long password 1"})); c != 200 {
		t.Fatalf("signing in: %d %v", c, out)
	}
	if _, body := openPage(t, b, srv, "/signin?fresh=1"); !strings.Contains(body, `id="password"`) || strings.Contains(body, "Demo-") {
		t.Errorf("the confirming page: %s", body)
	}
}
