package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/store"
)

// A batch from a browser without a session makes one session, shared by
// its requests, not one each: the others stayed listed for a month.
func TestBatchMakesOneSession(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	body := `{"requests":["/api/v1/me"` + strings.Repeat(`,"/api/v1/me","/api/v1/libraries"`, 9) + `]}`
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/batch", strings.NewReader(body))
	req.Header.Set("Remote-User", subject)
	req.Header.Set("Content-Type", "application/json")
	res, err := srv.Client().Do(req) // no cookies: no session yet
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("batch: %d", res.StatusCode)
	}
	ctx := context.Background()
	acct, err := st.AccountBySubject(ctx, subject)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := st.Sessions(ctx, acct.ID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("%d sessions, %v", len(sessions), err)
	}
	var cookies []string
	for _, c := range res.Cookies() {
		if strings.TrimPrefix(c.Name, "__Host-") == api.CookieName {
			cookies = append(cookies, c.Value)
		}
	}
	if len(cookies) != 1 {
		t.Errorf("session cookies: %v", res.Header.Values("Set-Cookie"))
	}
}

// A batch's body past 64 KiB is too large (413), not a bad request.
func TestBatchTooLarge(t *testing.T) {
	srv, _ := newServer(t)
	big := `{"requests":["/api/v1/me?x=` + strings.Repeat("a", 70<<10) + `"]}`
	if code, body := post(t, srv, "/api/v1/batch", big); code != http.StatusRequestEntityTooLarge {
		t.Errorf("%d %s", code, body)
	}
}
