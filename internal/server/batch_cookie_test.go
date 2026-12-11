package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/server/internal/cookie"
)

// A cookie set by a request of a batch is passed on even when that
// request then crashed or answered too much: the session it made exists.
// And the others see it, as a browser's next request would.
func TestBatchCookiesKept(t *testing.T) {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/boom", func(w http.ResponseWriter, r *http.Request) {
		cookie.Set(w, r, &http.Cookie{Name: "a", Value: "1"})
		panic("boom")
	})
	api.HandleFunc("GET /api/v1/huge", func(w http.ResponseWriter, r *http.Request) {
		cookie.Set(w, r, &http.Cookie{Name: "b", Value: "2"})
		w.Write(make([]byte, maxBatchAnswer+1))
	})
	for _, target := range []string{"/api/v1/boom", "/api/v1/huge"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/batch", strings.NewReader(`{"requests":["`+target+`"]}`))
		batch(api, slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
		if got := rec.Header().Values("Set-Cookie"); len(got) != 1 {
			t.Errorf("%s: cookies %v", target, got)
		}
	}

	seen := make(chan string, 1)
	api.HandleFunc("GET /api/v1/set", func(w http.ResponseWriter, r *http.Request) {
		release := cookie.Hold(r)
		defer release()
		if c, err := cookie.Get(r, "s"); err == nil {
			seen <- c.Value
			return
		}
		cookie.Set(w, r, &http.Cookie{Name: "s", Value: "made"})
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/batch", strings.NewReader(`{"requests":["/api/v1/set","/api/v1/set"]}`))
	batch(api, slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
	select {
	case v := <-seen:
		if v != "made" {
			t.Errorf("seen %q", v)
		}
	default:
		t.Error("the second request didn't see the first's cookie")
	}
	if got := rec.Header().Values("Set-Cookie"); len(got) != 1 {
		t.Errorf("cookies %v", got)
	}
}
