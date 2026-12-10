package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// The provider refusing a refresh with any OAuth error, not only
// invalid_grant (Overfin's client revoked: 401 invalid_client), ends the
// login at once; a 403 without one (a proxy in front of it) is an outage,
// and the login stays for the hour.
func TestRefreshRefusals(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(make([]byte, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, c := range []struct {
		status int
		body   string
		kept   bool
	}{
		{http.StatusBadRequest, `{"error":"invalid_grant"}`, false},
		{http.StatusUnauthorized, `{"error":"invalid_client"}`, false},
		{http.StatusBadRequest, `{"error":"unauthorized_client"}`, false},
		{http.StatusForbidden, `<html>Forbidden</html>`, true},
		{http.StatusBadGateway, ``, true},
	} {
		var srv *httptest.Server
		srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				io.WriteString(w, `{"issuer":"`+srv.URL+`","authorization_endpoint":"`+srv.URL+`/a","token_endpoint":"`+srv.URL+`/token","jwks_uri":"`+srv.URL+`/jwks"}`)
			case "/token":
				w.WriteHeader(c.status)
				io.WriteString(w, c.body)
			}
		}))
		a := &Auth{Store: st, Logger: slog.New(slog.DiscardHandler), LoginLifetime: 30 * 24 * time.Hour,
			Provider: &oidc.Provider{Issuer: srv.URL, ClientID: "overfin", ClientSecret: "s", HTTP: srv.Client()}}
		_, tok, err := st.CreateLogin(ctx, "sub", nil, "rt", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if l, _ := a.current(ctx, tok); (l != nil) != c.kept {
			t.Errorf("provider answered %d %s: login kept %v, want %v", c.status, c.body, l != nil, c.kept)
		}
		srv.Close()
	}
}
