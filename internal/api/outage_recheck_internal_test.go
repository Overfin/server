package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// A provider that hangs: the requests of one login due for a re-check,
// waiting behind the one that tried, don't each try again in turn (each up
// to the client's timeout): one call, the login accepted within the grace.
func TestOutageRecheckOnce(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(make([]byte, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var calls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			io.WriteString(w, `{"issuer":"`+srv.URL+`","authorization_endpoint":"`+srv.URL+`/a","token_endpoint":"`+srv.URL+`/token","jwks_uri":"`+srv.URL+`/jwks"}`)
		case "/token":
			calls.Add(1)
			select {
			case <-time.After(5 * time.Second):
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(srv.Close)
	c := srv.Client()
	c.Timeout = 300 * time.Millisecond // stands for NewClient's 15 s
	a := &Auth{Store: st, Logger: slog.New(slog.DiscardHandler), LoginLifetime: 30 * 24 * time.Hour,
		Provider: &oidc.Provider{Issuer: srv.URL, ClientID: "overfin", ClientSecret: "s", HTTP: c}}
	if err := a.Provider.Check(ctx); err != nil {
		t.Fatal(err)
	}
	_, tok, err := st.CreateLogin(ctx, "sub", nil, "rt", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	const n = 10
	var wg sync.WaitGroup
	start := time.Now()
	for range n {
		wg.Add(1)
		go func() { defer wg.Done(); a.current(ctx, tok) }()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("%d requests: %d token calls, the last answered after %v; want one", n, calls.Load(), time.Since(start))
	}
	if l, _ := a.current(ctx, tok); l == nil {
		t.Error("the login refused within the outage grace")
	}
}
