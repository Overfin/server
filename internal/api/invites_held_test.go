package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/feature"
	"github.com/overfin/server/internal/invites"
	"github.com/overfin/server/internal/store"
)

func heldSetup(t *testing.T, settings map[string]map[string]string) (srv *httptest.Server, st *store.Store, m *api.Managed, box *mailbox, tmpl string, dbs map[string]*sql.DB, admin func(string, string, any) map[string]any) {
	box = &mailbox{}
	panel := http.NewServeMux()
	srv, _ = newServerWith(t, options{managed: true, mailbox: box, store: &st, signIn: &m, template: &tmpl, admin: panel, dbs: &dbs,
		modules: []feature.Feature{invites.Feature{}}, settings: settings})
	admin = func(method, path string, body any) map[string]any {
		raw, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(method, "/admin/api/modules/invites"+path, bytes.NewReader(raw)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	return
}

func heldConfirm(t *testing.T, srv *httptest.Server, m *api.Managed, box *mailbox, email string) int {
	t.Helper()
	m.Wait()
	token := ""
	for _, e := range box.all() {
		if e.to == email {
			token = linkIn(e.body, "verify")
		}
	}
	b := newBrowser(srv)
	if c, out := signinPost(t, b, srv, "/api/v1/signin/verify", map[string]any{"link": token, "password": "a long password 1"}); c != 200 {
		t.Fatalf("confirming %s: %d %v", email, c, out)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/me", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	res, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// Someone who registered gets an account only with their invitation
// (rules 91, 92), even with invitations not required: once it's deleted,
// or their hold lapsed, none.
func TestRegisteredWithoutInvitationRefused(t *testing.T) {
	ctx := context.Background()
	srv, st, m, box, tmpl, dbs, admin := heldSetup(t, nil)
	register := func(link, email string) {
		t.Helper()
		b := newBrowser(srv)
		openPage(t, b, srv, link)
		if c, o := signinPost(t, b, srv, "/api/v1/register", checked(t, srv, map[string]any{"email": email})); c != 200 {
			t.Fatalf("%s registering: %d %v", email, c, o)
		}
	}
	noAccount := func(email string, code int) {
		t.Helper()
		if code != 403 {
			t.Errorf("%s: POST /me %d", email, code)
		}
		u, _ := st.UserByEmail(ctx, email)
		if acct, err := st.AccountBySubject(ctx, u.Subject); err == nil {
			t.Errorf("%s has an account: template %q, expires %v", email, acct.Template.ID, acct.Expires)
		}
	}
	it := admin("POST", "/templates", map[string]any{"name": "Trial", "accountTemplate": tmpl, "accessDays": 7, "validDays": 0, "maxUses": 1})

	// Deleted between registering and setting up.
	out := admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Cara"})
	register(strings.TrimPrefix(out["link"].(string), "https://media.example.org"), "cara@example.org")
	admin("DELETE", "/invites/"+out["invite"].(map[string]any)["id"].(string), nil)
	noAccount("cara@example.org", heldConfirm(t, srv, m, box, "cara@example.org"))

	// The hold lapsed: the single-use link went to someone else meanwhile.
	out = admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Ann"})
	link := strings.TrimPrefix(out["link"].(string), "https://media.example.org")
	register(link, "ann@example.org")
	m.Wait()
	if _, err := dbs["invites"].Exec(`UPDATE invites_uses SET held_until = unixepoch() - 1`); err != nil {
		t.Fatal(err)
	}
	register(link, "bob@example.org")
	noAccount("ann@example.org", heldConfirm(t, srv, m, box, "ann@example.org"))
}

// A registrant confirmed by an admin's setup link keeps their invitation's
// use held for the setup's 30 days, as their own confirming link does
// (it had only the registration's 8).
func TestSetupLinkKeepsHold(t *testing.T) {
	ctx := context.Background()
	srv, st, m, box, tmpl, dbs, admin := heldSetup(t, nil)
	it := admin("POST", "/templates", map[string]any{"name": "Trial", "accountTemplate": tmpl, "accessDays": 7, "validDays": 0, "maxUses": 1})
	out := admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Dora"})
	b := newBrowser(srv)
	openPage(t, b, srv, strings.TrimPrefix(out["link"].(string), "https://media.example.org"))
	if c, o := signinPost(t, b, srv, "/api/v1/register", checked(t, srv, map[string]any{"email": "dora@example.org"})); c != 200 {
		t.Fatalf("registering: %d %v", c, o)
	}
	m.Wait()
	u, err := st.UserByEmail(ctx, "dora@example.org")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SetupLink(ctx, u.Subject, true); err != nil {
		t.Fatal(err)
	}
	token := ""
	for _, e := range box.all() {
		if e.to == "dora@example.org" && strings.Contains(e.body, "#setup=") {
			token = linkIn(e.body, "setup")
		}
	}
	if c, o := signinPost(t, newBrowser(srv), srv, "/api/v1/setup/password", map[string]any{"link": token, "password": "dora's own, 2026"}); c != 200 {
		t.Fatalf("choosing: %d %v", c, o)
	}
	var until int64
	if err := dbs["invites"].QueryRow(`SELECT held_until FROM invites_uses WHERE hold_hash IS NOT NULL`).Scan(&until); err != nil {
		t.Fatal(err)
	}
	if left := time.Until(time.Unix(until, 0)); left < 20*24*time.Hour {
		t.Errorf("held %v more", left.Round(time.Hour))
	}
}
