package api_test

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// sentCookie is the cookie of that name a response sets (over HTTPS, as
// the test server is), nil if none.
func sentCookie(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == "__Host-"+name {
			return c
		}
	}
	return nil
}

// A login and a session in use slide, the browser's cookies with them:
// else the browser drops them their lifetime after the sign-in, however
// much they're used (rule 24: a login ends after that long without use).
func TestManagedCookiesSlide(t *testing.T) {
	var st *store.Store
	var path string
	srv, _ := newServerWith(t, options{managed: true, store: &st, dbPath: &path})
	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "ann@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)
	st.CreateAccount(ctx, ann.Subject, store.NewOwner{Name: "Ann"})
	b := newBrowser(srv)
	if c, out := signinPost(t, b, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"})); c != 200 {
		t.Fatalf("signing in: %d %v", c, out)
	}
	res, _ := visit(t, b, srv, "/api/v1/me", nil)
	session := sentCookie(res, api.CookieName)
	if res.StatusCode != 200 || session == nil {
		t.Fatalf("me: %d, session cookie %v", res.StatusCode, session)
	}
	// Used again within the minute: nothing slides, nothing is sent.
	if res, _ := visit(t, b, srv, "/api/v1/me", nil); sentCookie(res, api.LoginCookie) != nil || sentCookie(res, api.CookieName) != nil {
		t.Errorf("cookies sent again without a slide: %v", res.Cookies())
	}
	// Half an hour on (the test lifetime is an hour), in use all along.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`UPDATE logins SET checked_at = checked_at - 1800, last_active_at = last_active_at - 1800`,
		`UPDATE sessions SET last_active_at = last_active_at - 1800`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	res, _ = visit(t, b, srv, "/api/v1/me", nil)
	login, again := sentCookie(res, api.LoginCookie), sentCookie(res, api.CookieName)
	if res.StatusCode != 200 || login == nil || login.MaxAge != 3600 || again == nil || again.MaxAge != 3600 || again.Value != session.Value {
		t.Errorf("after a slide: %d, login cookie %v, session cookie %v", res.StatusCode, login, again)
	}
}

// An OpenID Connect login confirmed again slides, its cookie with it.
func TestLoginCookieSlides(t *testing.T) {
	idp := newFakeIdP(t)
	srv, _ := newServerWith(t, options{provider: idp.provider(), login: true})
	b := newBrowser(srv)
	logIn(t, b, srv, idp, subject, "/movies")
	var token string
	for _, c := range b.Jar.Cookies(mustURL(srv.URL)) {
		if c.Name == "__Host-"+api.LoginCookie {
			token = c.Value
		}
	}
	// Every request here re-checks the login (no recheck interval in tests).
	res, _ := visit(t, b, srv, "/api/v1/me", nil)
	if c := sentCookie(res, api.LoginCookie); res.StatusCode != 200 || c == nil || c.Value != token || c.MaxAge != 3600 {
		t.Errorf("after a re-check: %d, login cookie %v", res.StatusCode, c)
	}
}
