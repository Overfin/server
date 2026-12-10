package api_test

import (
	"context"
	"testing"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// A link confirming the address signs in: one emailed before a password
// reset no longer does after it.
func TestVerifyLinkEndsWithAReset(t *testing.T) {
	box := &mailbox{}
	var st *store.Store
	var m *api.Managed
	srv, _ := newServerWith(t, options{managed: true, mailbox: box, store: &st, signIn: &m})
	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "ann@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)
	if err := st.SetupDone(ctx, ann.Subject, true, false); err != nil { // confirmed=0
		t.Fatal(err)
	}
	b := newBrowser(srv)
	if c, out := signinPost(t, b, srv, "/api/v1/signin/resend", checked(t, srv, map[string]any{"email": "ann@example.org"})); c != 200 {
		t.Fatalf("resend: %d %v", c, out)
	}
	m.Wait()
	verify := linkIn(box.all()[len(box.all())-1].body, "verify")
	if verify == "" {
		t.Fatal("no verify link")
	}
	if c, out := signinPost(t, b, srv, "/api/v1/reset", checked(t, srv, map[string]any{"email": "ann@example.org"})); c != 200 {
		t.Fatalf("ask reset: %d %v", c, out)
	}
	m.Wait()
	reset := linkIn(box.all()[len(box.all())-1].body, "reset")
	if c, out := signinPost(t, b, srv, "/api/v1/reset/password", map[string]any{"link": reset, "password": "a new one, 2026"}); c != 200 {
		t.Fatalf("reset: %d %v", c, out)
	}
	attacker := newBrowser(srv)
	signinPost(t, attacker, srv, "/api/v1/signin/verify", map[string]any{"link": verify})
	if res, body := visit(t, attacker, srv, "/api/v1/me/signin", nil); res.StatusCode == 200 {
		t.Errorf("an old verify link signed in after the password reset: %s", body)
	}
}
