package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// A browser in kids mode stays in it until a fresh login (SECURITY.md rule
// 31), whatever happens to its session: the login keeps it. Deleting the
// session's cookie (the login's kept) used to start a new session on the
// owner profile; the kids profile deleted by the owner turned the session
// into the owner's.
func TestKidsModeKeptByTheLogin(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{managed: true, store: &st})
	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "ann@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)
	acct, _, _ := st.CreateAccount(ctx, ann.Subject, store.NewOwner{Name: "Ann"})

	b := newBrowser(srv)
	if c, out := signinPost(t, b, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"})); c != 200 {
		t.Fatalf("signing in: %d %v", c, out)
	}
	send := func(method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		res, err := b.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
	active := func() string {
		t.Helper()
		_, body := send("GET", "/api/v1/me", "")
		var me struct {
			ActiveProfile *struct{ ID string } `json:"activeProfile"`
		}
		json.Unmarshal([]byte(body), &me)
		if me.ActiveProfile == nil {
			return ""
		}
		return me.ActiveProfile.ID
	}
	// dropSession forgets the session's cookie, keeping the login's.
	dropSession := func() {
		t.Helper()
		u, _ := url.Parse(srv.URL)
		jar, _ := cookiejar.New(nil)
		var kept []*http.Cookie
		for _, c := range b.Jar.Cookies(u) {
			if strings.Contains(c.Name, api.LoginCookie) {
				kept = append(kept, c)
			}
		}
		if len(kept) != 1 {
			t.Fatalf("login cookie: %v", b.Jar.Cookies(u))
		}
		jar.SetCookies(u, kept)
		b.Jar = jar
	}

	owner := active()
	if owner == "" {
		t.Fatal("no owner profile at sign-in")
	}
	code, body := send("POST", "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":8}`)
	kid := between(body, `"id":"`, `"`)
	if code != 201 && code != 200 || kid == "" {
		t.Fatalf("kids profile: %d %s", code, body)
	}
	if code, body := send("POST", "/api/v1/profiles/"+kid+"/activate", `{}`); code != 200 {
		t.Fatalf("to the kids profile: %d %s", code, body)
	}

	// (a) The session's cookie deleted: the next session is the kid's.
	dropSession()
	if got := active(); got != kid {
		t.Errorf("a new session in kids mode is on %q, want the kids profile %q (owner %q)", got, kid, owner)
	}
	if code, body := send("POST", "/api/v1/profiles/"+owner+"/activate", `{}`); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Errorf("to the owner from a new session, no fresh login: %d %s", code, body)
	}

	// (b) The kids profile deleted: no profile, for this session and a new
	// one, never the owner's.
	if err := st.DeleteProfile(ctx, acct.ID, kid); err != nil {
		t.Fatal(err)
	}
	if code, body := send("GET", "/api/v1/libraries", ""); code != 403 || !strings.Contains(body, "profile-required") {
		t.Errorf("its kids profile deleted: %d %s", code, body)
	}
	dropSession()
	if code, body := send("GET", "/api/v1/libraries", ""); code != 403 || !strings.Contains(body, "profile-required") {
		t.Errorf("its kids profile deleted, a new session: %d %s", code, body)
	}
	if code, body := send("POST", "/api/v1/profiles/"+owner+"/activate", `{}`); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Errorf("to the owner with no profile, no fresh login: %d %s", code, body)
	}

	// A fresh login leaves kids mode, for good: a new session is the
	// owner's again.
	loggedInAgain(t, st, ann.Subject, time.Now())
	if code, body := send("POST", "/api/v1/profiles/"+owner+"/activate", `{}`); code != 200 {
		t.Fatalf("to the owner after a fresh login: %d %s", code, body)
	}
	dropSession()
	if got := active(); got != owner {
		t.Errorf("out of kids mode, a new session is on %q, want the owner %q", got, owner)
	}
}
