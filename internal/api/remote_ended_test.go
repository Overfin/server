package api_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A paired server's playback that ends here while the paired server is
// asked: the browser gets the ticket's refusal, not an empty 200.
func TestRemoteEndedMidFetchRefused(t *testing.T) {
	var block atomic.Bool
	arrived := make(chan struct{}, 4)
	x := pairForPlayWith(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if block.Load() && strings.HasPrefix(r.URL.Path, "/api/v1/stream/") {
				arrived <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
				}
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	s := x.playPeer(t)
	block.Store(true)
	type res struct {
		code int
		body string
	}
	done := make(chan res, 1)
	go func() {
		c, b := viewerGet(t, x.srvA, s.URL())
		done <- res{c, b}
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("B never asked")
	}
	if !x.pbA.EndByAdmin(s.ID) {
		t.Fatal("not ended")
	}
	select {
	case r := <-done:
		if r.code == 200 {
			t.Errorf("ended mid-fetch: %d, body %q (empty 200 instead of a refusal)", r.code, r.body)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no answer")
	}
}
