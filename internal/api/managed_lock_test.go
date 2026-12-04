package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// lockSend sends a JSON request as browser b, from the site.
func lockSend(t *testing.T, b *http.Client, srv *httptest.Server, method, path string, body any) (int, map[string]any) {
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

// A locked account (a demo's, shared by everyone) keeps its password and
// stays: no changing it, signed in or with a reset link, and no deleting
// the account. Unlocked, both work again.
func TestManagedLockedAccount(t *testing.T) {
	box := &mailbox{}
	var st *store.Store
	var m *api.Managed
	srv, _ := newServerWith(t, options{managed: true, mailbox: box, store: &st, signIn: &m, freshFor: time.Minute})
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
	// A reset link asked before the lock.
	if c, out := signinPost(t, b, srv, "/api/v1/reset", checked(t, srv, map[string]any{"email": "ann@example.org"})); c != 200 || out["sent"] != true {
		t.Fatalf("asking a reset link: %d %v", c, out)
	}
	m.Wait()
	if len(box.all()) != 1 {
		t.Fatalf("emails before the lock: %+v", box.all())
	}
	link := linkIn(box.all()[0].body, "reset")

	if err := st.SetUserLocked(ctx, ann.Subject, true); err != nil {
		t.Fatal(err)
	}
	if c, out := lockSend(t, b, srv, "GET", "/api/v1/me/signin", nil); c != 200 || out["locked"] != true {
		t.Errorf("signin info: %d %v", c, out)
	}
	if c, out := lockSend(t, b, srv, "PUT", "/api/v1/me/password", map[string]string{"password": "another long password 2"}); c != 403 || out["type"] != "account-locked" {
		t.Errorf("changing the password: %d %v", c, out)
	}
	// Confirmed it's them just before: only the lock stands in the way.
	if c, out := signinPost(t, b, srv, "/api/v1/signin", map[string]any{"password": "a long password 1", "fresh": true}); c != 200 {
		t.Fatalf("the step-up: %d %v", c, out)
	}
	if c, out := lockSend(t, b, srv, "DELETE", "/api/v1/me", nil); c != 403 || out["type"] != "account-locked" {
		t.Errorf("deleting the account: %d %v", c, out)
	}
	if _, err := st.AccountBySubject(ctx, ann.Subject); err != nil {
		t.Errorf("the account is gone: %v", err)
	}
	if c, out := signinPost(t, newBrowser(srv), srv, "/api/v1/reset/password", map[string]any{"link": link, "password": "a new one, 2026"}); c != 403 || out["type"] != "account-locked" {
		t.Errorf("the reset link from before: %d %v", c, out)
	}
	// Asking for a link answers as always, and sends none.
	if c, out := signinPost(t, b, srv, "/api/v1/reset", checked(t, srv, map[string]any{"email": "ann@example.org"})); c != 200 || out["sent"] != true {
		t.Errorf("asking a reset link, locked: %d %v", c, out)
	}
	m.Wait()
	if len(box.all()) != 1 {
		t.Errorf("a reset link went to a locked account: %+v", box.all())
	}
	// Made to choose a new password, locked: refused too.
	st.SetMustChange(ctx, ann.Subject, true)
	if c, out := signinPost(t, b, srv, "/api/v1/signin/password", map[string]any{"password": "my own one, 2026", "return": "/"}); c != 403 || out["type"] != "account-locked" {
		t.Errorf("choosing one's password, locked: %d %v", c, out)
	}
	st.SetMustChange(ctx, ann.Subject, false)
	if u, _ := st.UserByEmail(ctx, "ann@example.org"); !password.Check(u.PasswordHash, "a long password 1") {
		t.Error("the locked password changed")
	}

	if err := st.SetUserLocked(ctx, ann.Subject, false); err != nil {
		t.Fatal(err)
	}
	if c, out := lockSend(t, b, srv, "GET", "/api/v1/me/signin", nil); c != 200 || out["locked"] != false {
		t.Errorf("signin info, unlocked: %d %v", c, out)
	}
	if c, out := lockSend(t, b, srv, "PUT", "/api/v1/me/password", map[string]string{"password": "another long password 2"}); c != 200 {
		t.Errorf("changing the password, unlocked: %d %v", c, out)
	}
}
