package overfin

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/emails"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// The emails' links read the site's address while a reload or a features
// change replaces the configuration (under g.mu): no data race (go test
// -race).
func TestSiteReadUnderTheLock(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(bytes.Repeat([]byte{4}, 32))
	db, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	g := &gateway{sh: &shared{db: db, emails: &emails.Writer{Store: db, Logger: logger}, logger: logger}, cfg: &config.Config{}}
	port, _ := smtpServer(t)
	if _, err := g.SetMail(ctx, config.Mail{Host: "127.0.0.1", Port: port, TLS: "none", From: "o@example.org"}, "", "admin@example.org"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 50 {
			g.mu.Lock()
			g.cfg = &config.Config{}
			g.mu.Unlock()
		}
	}()
	for range 5 {
		g.SendSample(ctx, "reset", "admin@example.org")
		g.SendInvitation(ctx, "ann@example.org", "https://media.example.org/invite/x")
	}
	wg.Wait()
}
