package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// A screen whose login ended (a new password elsewhere, rule
// 109) kept its session row and cookie. Signed in again by a code (rule
// 117: "a login of its own on that account, not a fresh one ... starting
// without a profile when the owner's has a PIN"), it picked that old
// session up: the owner's PIN-protected profile still active, and the
// step-up done on it still fresh.
func TestCodeLoginDoesntResumeEndedSession(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{managed: true, store: &st, site: true})
	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "ann@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)
	_, owner, _ := st.CreateAccount(ctx, ann.Subject, store.NewOwner{Name: "Ann"})

	// The TV: Ann signs in with her password, is on her own profile, gives
	// it a PIN, and confirms it's her (step-up).
	tv := newBrowser(srv)
	if c, out := signinPost(t, tv, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"})); c != 200 {
		t.Fatalf("tv signs in: %d %v", c, out)
	}
	if res, _ := visit(t, tv, srv, "/api/v1/me", nil); res.StatusCode != 200 {
		t.Fatalf("tv me: %d", res.StatusCode)
	}
	pinReq, _ := http.NewRequest("PUT", srv.URL+"/api/v1/profiles/"+owner.ID+"/pin", strings.NewReader(`{"pin":"1234"}`))
	pinReq.Header.Set("Content-Type", "application/json")
	pinReq.Header.Set("Sec-Fetch-Site", "same-origin")
	if res, err := tv.Do(pinReq); err != nil || res.StatusCode != 204 {
		t.Fatalf("owner's PIN: %v %v", err, res)
	} else {
		res.Body.Close()
	}
	if c, out := signinPost(t, tv, srv, "/api/v1/signin", map[string]any{"password": "a long password 1", "fresh": true}); c != 200 {
		t.Fatalf("tv step-up: %d %v", c, out)
	}

	// A new password elsewhere ends the TV's login (what setPassword,
	// changePassword and endOtherSessions' login part call).
	if err := st.DeleteOtherLogins(ctx, ann.Subject, "none"); err != nil {
		t.Fatal(err)
	}
	if res, _ := visit(t, tv, srv, "/api/v1/me", nil); res.StatusCode != 401 {
		t.Fatalf("tv after its login ended: %d", res.StatusCode)
	}

	// Ann, on her phone, signs the TV in again with a code.
	phone := newBrowser(srv)
	if c, out := signinPost(t, phone, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"})); c != 200 {
		t.Fatalf("phone signs in: %d %v", c, out)
	}
	if c, out := signinPost(t, phone, srv, "/api/v1/profiles/"+owner.ID+"/activate", map[string]any{"pin": "1234"}); c != 200 {
		t.Fatalf("phone picks the owner: %d %v", c, out)
	}
	_, got := signinPost(t, tv, srv, "/api/v1/device/start", checked(t, srv, map[string]any{}))
	if c, out := signinPost(t, phone, srv, "/api/v1/device/confirm", map[string]any{"code": got["code"]}); c != 204 {
		t.Fatalf("confirm: %d %v", c, out)
	}
	if c, out := signinPost(t, tv, srv, "/api/v1/device/check", map[string]any{}); c != 200 || out["next"] == nil {
		t.Fatalf("collect: %d %v", c, out)
	}

	// Rule 117: no profile until the owner's PIN is typed.
	res, body := visit(t, tv, srv, "/api/v1/me", nil)
	var me map[string]any
	json.Unmarshal([]byte(body), &me)
	if res.StatusCode != 200 || me["activeProfile"] != nil {
		t.Errorf("code login starts on a profile (owner has a PIN): %d activeProfile=%v", res.StatusCode, me["activeProfile"])
	}
	// Rule 117/31: the code's login is not fresh. Deleting the account needs
	// a step-up (403), not 204.
	del, _ := http.NewRequest("DELETE", srv.URL+"/api/v1/me", nil)
	del.Header.Set("Sec-Fetch-Site", "same-origin")
	dres, err := tv.Do(del)
	if err != nil {
		t.Fatal(err)
	}
	dres.Body.Close()
	if dres.StatusCode != http.StatusForbidden {
		t.Errorf("code login deletes the account without a step-up: %d (want 403 step-up-required)", dres.StatusCode)
	}
}
