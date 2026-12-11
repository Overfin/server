package overfin

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/keys"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

// While TMDB takes its time over a new token, the gateway's other calls
// (the panel's, the keepers') don't wait for it.
func TestTMDBTokenCheckedUnlocked(t *testing.T) {
	asked, release := make(chan struct{}), make(chan struct{})
	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(asked)
		<-release
		io.WriteString(w, `{"success":true}`)
	}))
	defer tmdbSrv.Close()
	defer close(release)
	old := tmdbBase
	tmdbBase = tmdbSrv.URL
	defer func() { tmdbBase = old }()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "overfin.db")
	cfgPath := filepath.Join(dir, "overfin.toml")
	os.WriteFile(cfgPath, []byte(strings.ReplaceAll(baseConfig, "%DB%", dbPath)), 0o600)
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
	sh, err := newShared(cfg, db, nil, k, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	g, err := newGateway(cfgPath, cfg, sh)
	if err != nil {
		t.Fatal(err)
	}
	go g.SetTMDBToken(context.Background(), "eyJhbGciOiJIUzI1NiJ9.eyJ0ZXN0Ijp0cnVlfQ.test-signature-for-overfin")
	<-asked
	answered := make(chan struct{})
	go func() {
		g.TMDBToken()
		close(answered)
	}()
	select {
	case <-answered:
	case <-time.After(2 * time.Second):
		t.Fatal("the panel waited for TMDB's answer")
	}
}
