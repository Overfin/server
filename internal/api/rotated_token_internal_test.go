package api

import (
	"context"
	"encoding/base64"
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

// A provider that rotates refresh tokens answers a re-check with a new
// one, its signing keys out of reach: the new one is kept, so the next
// re-check, the old one spent, doesn't end the login.
func TestRecheckKeepsARotatedToken(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(make([]byte, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"k"}`))
	spent := map[string]bool{} // each refresh token works once
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			io.WriteString(w, `{"issuer":"`+srv.URL+`","authorization_endpoint":"`+srv.URL+`/a","token_endpoint":"`+srv.URL+`/token","jwks_uri":"`+srv.URL+`/jwks"}`)
		case "/jwks":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/token":
			r.ParseForm()
			rt := r.PostForm.Get("refresh_token")
			if spent[rt] {
				rt = "spent"
			}
			spent[rt] = true
			switch rt {
			case "rt":
				io.WriteString(w, `{"id_token":"`+header+`.e30.c2ln","refresh_token":"rt2"}`)
			case "rt2":
				io.WriteString(w, `{"refresh_token":"rt3"}`)
			default:
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":"invalid_grant"}`)
			}
		}
	}))
	t.Cleanup(srv.Close)
	auth := func() *Auth {
		return &Auth{Store: st, Logger: slog.New(slog.DiscardHandler), LoginLifetime: 30 * 24 * time.Hour,
			Provider: &oidc.Provider{Issuer: srv.URL, ClientID: "overfin", ClientSecret: "s", HTTP: srv.Client()}}
	}
	_, token, err := st.CreateLogin(ctx, "sub", nil, "rt", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := auth().current(ctx, token); l == nil {
		t.Fatal("refused, the keys out of reach")
	}
	if l, _ := auth().current(ctx, token); l == nil {
		t.Error("ended at the next re-check: the rotated token was lost")
	}
}
