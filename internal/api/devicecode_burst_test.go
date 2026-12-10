package api_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// Wrong codes sent at once are counted before any is looked up (rule 118):
// no more than 10 are tried, and a right code isn't counted as a try.
func TestDeviceCodeBurst(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{managed: true, store: &st, site: true})
	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "ann@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)
	phone := newBrowser(srv)
	signinPost(t, phone, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"}))

	tv := newBrowser(srv)
	_, got := signinPost(t, tv, srv, "/api/v1/device/start", checked(t, srv, map[string]any{}))
	// A right code looked at 5 times counts for nothing.
	for range 5 {
		if c, _ := signinPost(t, phone, srv, "/api/v1/device/look", map[string]any{"code": got["code"]}); c != 200 {
			t.Fatalf("right code: %d", c)
		}
	}
	var tried atomic.Int32
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			code := "BBBBBB" + string(rune('B'+i/20)) + string(rune('B'+i%20))
			if c, _ := signinPost(t, phone, srv, "/api/v1/device/look", map[string]any{"code": code}); c == 404 {
				tried.Add(1)
			}
		})
	}
	wg.Wait()
	if n := tried.Load(); n != 10 {
		t.Errorf("wrong codes tried at once: %d, want 10", n)
	}
}
