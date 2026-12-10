package overfin

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/keys"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

func rebuildGateway(t *testing.T) *gateway {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "overfin.db")
	cfgPath := filepath.Join(dir, "overfin.toml")
	if err := os.WriteFile(cfgPath, []byte(strings.ReplaceAll(baseConfig, "%DB%", dbPath)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath, env("a"))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := keys.Derive(cfg.Secrets.Key)
	box, _ := seal.New(k.TokenEncryption)
	db, err := store.Open(context.Background(), dbPath, box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	sh := &shared{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), db: db, keys: k,
		images: images.New(1 << 20), tickets: playback.NewTickets(time.Hour)}
	g, err := newGateway(cfgPath, cfg, sh)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The sign-in's limits (rules 48, 103) outlast a rebuild (a feature saved
// in the panel, TMDB's token, a reload), and the Provisioners of every
// build and the panel's share creation's locks and limits (rules 23, 87).
func TestSignInLimitsSurviveRebuild(t *testing.T) {
	g := rebuildGateway(t)
	post := func() int {
		r := httptest.NewRequest("POST", "/api/v1/signin", strings.NewReader(`{"email":"a@example.org","password":"x"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, r)
		return rec.Code
	}
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		limited = post() == 429
	}
	if !limited {
		t.Fatal("never limited: the test doesn't reach the limiter")
	}
	if code := post(); code != 429 {
		t.Fatalf("still limited expected, got %d", code)
	}
	// The operator saves the panel's features, unchanged.
	if err := g.SetFeatures(context.Background(), g.Features()); err != nil {
		t.Fatal(err)
	}
	if code := post(); code != 429 {
		t.Errorf("after a features save, the same address is no longer limited: %d", code)
	}
	if p := g.Provisioner(); p.Shared == nil || p.Shared != g.sh.accounts {
		t.Error("the panel's Provisioner has locks and limits of its own")
	}
}
