package overfin

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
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

// A reload changing what Pocket ID was given gives it again first: Pocket
// ID refusing it refuses the reload, the running one staying; taking it,
// the reload goes on and the start's setting up stops (it would give the
// old values).
func TestReloadGivesPocketIDAgain(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "overfin.db")
	cfgPath := filepath.Join(dir, "overfin.toml")
	write := func(group string) {
		t.Helper()
		content := `[identity]
mode = "oidc"
required_group = "` + group + `"
[storage]
path = "` + dbPath + `"
[site]
url = "https://m.example.org"
[oidc]
issuer = "https://id.example.org"
client_id = "overfin"
redirect_url = "https://m.example.org/api/v1/auth/callback"
[connector]
kind = "pocketid"
url = "https://id.example.org"
`
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	vars := map[string]string{
		"OVERFIN_SECRET_KEY":         base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32))),
		"OVERFIN_OIDC_CLIENT_SECRET": "s",
		"OVERFIN_CONNECTOR_TOKEN":    "t",
	}
	getenv := func(name string) string { return vars[name] }
	write("media")
	cfg, err := config.Load(cfgPath, getenv)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := keys.Derive(cfg.Secrets.Key)
	box, _ := seal.New(k.TokenEncryption)
	db, err := store.Open(context.Background(), dbPath, box)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sh := &shared{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), db: db, keys: k,
		images: images.New(1 << 20), tickets: playback.NewTickets(time.Hour)}
	g, err := newGateway(cfgPath, cfg, sh)
	if err != nil {
		t.Fatal(err)
	}
	startCtx, stopStart := context.WithCancel(context.Background())
	g.stopPocketID = stopStart

	var given []string
	refuse := true
	old := pocketIDAgain
	pocketIDAgain = func(_ context.Context, c *config.Config) error {
		given = append(given, c.Identity.RequiredGroup)
		if refuse {
			return errors.New("Pocket ID can't be reached")
		}
		return nil
	}
	defer func() { pocketIDAgain = old }()

	write("family")
	if err := g.reload(getenv); err == nil {
		t.Fatal("reload taken while Pocket ID refused")
	}
	if g.cfg.Identity.RequiredGroup != "media" || startCtx.Err() != nil {
		t.Errorf("refused reload: group %q, start stopped %v", g.cfg.Identity.RequiredGroup, startCtx.Err())
	}
	refuse = false
	if err := g.reload(getenv); err != nil {
		t.Fatal(err)
	}
	if g.cfg.Identity.RequiredGroup != "family" || startCtx.Err() == nil {
		t.Errorf("reload: group %q, start stopped %v", g.cfg.Identity.RequiredGroup, startCtx.Err())
	}
	// Nothing Pocket ID has changed: not asked again.
	if err := g.reload(getenv); err != nil {
		t.Fatal(err)
	}
	if len(given) != 2 || given[1] != "family" {
		t.Errorf("Pocket ID given %v", given)
	}
}
