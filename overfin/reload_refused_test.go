package overfin

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/keys"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

// A reload whose build fails says "nothing changes"; the SMTP server was
// switched already (build stored it before anything could fail).
func TestRefusedReloadChangesNothing(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "overfin.db")
	cfgPath := filepath.Join(dir, "overfin.toml")
	siteDir := filepath.Join(dir, "own", "site")
	if err := os.MkdirAll(siteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(extra string) {
		t.Helper()
		content := strings.ReplaceAll(baseConfig, "%DB%", dbPath) + extra
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[mail]\nhost = \"smtp1.example.org\"\nfrom = \"a@example.org\"\n")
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
	defer db.Close()
	sh := &shared{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), db: db, keys: k,
		images: images.New(1 << 20), tickets: playback.NewTickets(time.Hour)}
	g, err := newGateway(cfgPath, cfg, sh)
	if err != nil {
		t.Fatal(err)
	}
	// A folder the config accepts (it exists) but newSite refuses (one of
	// Overfin's own folders).
	old := files.Own
	files.Own = append(clonePaths(old), filepath.Join(dir, "own"))
	defer func() { files.Own = old }()
	write("[mail]\nhost = \"smtp2.example.org\"\nfrom = \"a@example.org\"\n[site]\nserve = \"" + siteDir + "\"\n")
	if err := g.reload(env("a")); err == nil {
		t.Fatal("reload accepted")
	} else {
		t.Logf("reload refused: %v", err)
	}
	if h := sh.mail.Load().Host; h != "smtp1.example.org" {
		t.Errorf("reload refused, but emails now go through %s", h)
	}
}

func clonePaths(s []string) []string { return append([]string(nil), s...) }
