package api

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// A reset cut short while it waits to hash the new password leaves its
// link working: the link is used up only once the password is hashed.
func TestResetCutShortKeepsLink(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(make([]byte, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, err := st.CreateUser(ctx, "ann@example.org", false)
	if err != nil {
		t.Fatal(err)
	}
	// A logger: a slow run (-race) can pass the deadline in an earlier read,
	// which logs.
	m := &Managed{Sessions: &Sessions{}, Store: st, CodeKey: make([]byte, 32), Logger: slog.New(slog.DiscardHandler)}
	m.init()
	link := strings.Repeat("a", 43)
	if err := st.AddEmailLink(ctx, store.EmailLink{Subject: u.Subject, LinkHash: m.hash("reset", link),
		Purpose: "reset", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	// Every hashing slot taken: the request waits, then is cut short.
	for range cap(m.hashing) {
		m.hashing <- struct{}{}
	}
	cut, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	r := httptest.NewRequestWithContext(cut, "POST", "/api/v1/reset/password",
		strings.NewReader(`{"link":"`+link+`","password":"a long password 1"}`))
	r.Header.Set("Content-Type", "application/json")
	m.reset(httptest.NewRecorder(), r)
	if _, err := st.PeekEmailLink(ctx, "reset", m.hash("reset", link)); err != nil {
		t.Errorf("the link after a reset cut short: %v", err)
	}
}
