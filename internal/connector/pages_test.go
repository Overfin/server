package connector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A provider sending pages of users the listing leaves out, and always
// another page, is read for maxPages pages at most.
func TestPeoplePagesBounded(t *testing.T) {
	for name, answer := range map[string]string{
		"authentik": `{"pagination":{"next":2},"results":[{"uid":"","username":"x"}]}`,
		"pocketid":  `{"data":[{"id":"","username":"x"}],"pagination":{"totalPages":1000000}}`,
	} {
		var pages atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pages.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(answer))
		}))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var err error
		if name == "authentik" {
			_, err = (&Authentik{BaseURL: srv.URL, Token: "t", HTTP: srv.Client()}).People(ctx)
		} else {
			_, err = (&PocketID{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}).People(ctx)
		}
		cancel()
		srv.Close()
		if n := pages.Load(); n > maxPages {
			t.Errorf("%s: %d pages read (%v), at most %d", name, n, err, maxPages)
		}
	}
}
