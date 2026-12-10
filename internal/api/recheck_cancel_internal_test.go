package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// The request that happens to carry a re-check is cancelled by the
// browser (navigation, a poster scrolled away) after the provider rotated
// the refresh token: the new one was never read, the old one spent, and
// the next re-check ended a login nobody revoked. The refresh runs to its
// end now.
func TestRecheckOutlivesItsRequest(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(make([]byte, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var mu sync.Mutex
	spent := map[string]bool{}
	rotated := make(chan struct{}, 1)
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			io.WriteString(w, `{"issuer":"`+srv.URL+`","authorization_endpoint":"`+srv.URL+`/a","token_endpoint":"`+srv.URL+`/token","jwks_uri":"`+srv.URL+`/jwks"}`)
		case "/token":
			r.ParseForm()
			rt := r.PostForm.Get("refresh_token")
			mu.Lock()
			was := spent[rt]
			spent[rt] = true
			mu.Unlock()
			if was {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			rotated <- struct{}{}
			time.Sleep(200 * time.Millisecond) // the answer is on its way
			io.WriteString(w, `{"refresh_token":"`+rt+`-next"}`)
		}
	}))
	t.Cleanup(srv.Close)
	auth := &Auth{Store: st, Logger: slog.New(slog.DiscardHandler), LoginLifetime: 30 * 24 * time.Hour,
		Recheck:  time.Nanosecond,
		Provider: &oidc.Provider{Issuer: srv.URL, ClientID: "overfin", ClientSecret: "s", HTTP: srv.Client()}}
	_, token, err := st.CreateLogin(ctx, "sub", nil, "rt", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_ = auth.Provider.Check(ctx)
	rctx, cancel := context.WithCancel(ctx)
	go func() { <-rotated; cancel() }()
	if l, _ := auth.current(rctx, token); l == nil {
		t.Fatal("refused at the cancelled request")
	}
	auth.failed.Clear()
	time.Sleep(300 * time.Millisecond)
	if l, _ := auth.current(ctx, token); l == nil {
		t.Error("login ended at the next re-check: the rotated token was lost when the browser cancelled a request")
	}
}
