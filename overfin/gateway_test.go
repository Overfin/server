package overfin

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/keys"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

const baseConfig = `
[identity]
mode = "managed"
[storage]
path = "%DB%"
`

func env(key string) func(string) string {
	vars := map[string]string{
		"OVERFIN_SECRET_KEY": base64.StdEncoding.EncodeToString([]byte(strings.Repeat(key, 32))),
	}
	return func(name string) string { return vars[name] }
}

// status asks the gateway for path, as a logged-out visitor.
func status(g http.Handler, path string) int {
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec.Code
}

func TestReload(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "overfin.db")
	cfgPath := filepath.Join(dir, "overfin.toml")
	write := func(extra string) {
		t.Helper()
		content := strings.ReplaceAll(baseConfig, "%DB%", dbPath) + extra
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("")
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
	// The library is always on.
	if code := status(g, "/api/v1/libraries"); code != 401 {
		t.Fatalf("library: %d", code)
	}
	limit := func() int { return g.Features().Limits.MaxTranscodesTotal }

	// The panel changes a setting: it applies at once, and is saved.
	f := g.Features()
	f.Limits.MaxTranscodesTotal = 7
	if err := g.SetFeatures(context.Background(), f); err != nil {
		t.Fatalf("set features: %v", err)
	}
	if limit() != 7 {
		t.Fatalf("not applied: %d", limit())
	}
	if raw, _, _ := db.Features(context.Background()); !strings.Contains(string(raw), `"maxTranscodesTotal":7`) {
		t.Errorf("not saved: %s", raw)
	}
	// Invalid settings change nothing.
	bad := f
	bad.Limits.OnLimit = "explode" // no such choice
	if err := g.SetFeatures(context.Background(), bad); err == nil {
		t.Error("invalid features accepted")
	}
	if limit() != 7 {
		t.Error("running settings lost")
	}

	// Reloading the file keeps the database's features, even if the file
	// says otherwise.
	write("[limits]\nmax_transcodes_total = 3\n")
	if err := g.reload(env("a")); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if limit() != 7 {
		t.Error("the file overrode the panel")
	}

	// What can't change live, or can't load, is refused as a whole.
	refused := map[string]func(){
		"broken file":       func() { write("[limits\n") },
		"new panel address": func() { write("[admin]\nlisten = \":9090\"\n") },
	}
	for name, change := range refused {
		change()
		if err := g.reload(env("a")); err == nil {
			t.Errorf("%s: reloaded", name)
		}
		if limit() != 7 {
			t.Errorf("%s: running configuration lost", name)
		}
	}
	write("")
	if err := g.reload(env("b")); err == nil || !strings.Contains(err.Error(), "OVERFIN_SECRET_KEY") {
		t.Errorf("new secret key: %v", err)
	}
}

// On the first start, the file's feature settings fill the empty database.
func TestFeaturesImportedOnce(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "overfin.db")
	cfgPath := filepath.Join(dir, "overfin.toml")
	os.WriteFile(cfgPath, []byte(strings.ReplaceAll(baseConfig, "%DB%", dbPath)+"[limits]\nmax_transcodes_total = 4\n"), 0o600)
	cfg, err := config.Load(cfgPath, env("a"))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := keys.Derive(cfg.Secrets.Key)
	box, _ := seal.New(k.TokenEncryption)
	db, _ := store.Open(context.Background(), dbPath, box)
	defer db.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	got, err := effective(context.Background(), cfg, db, logger)
	if err != nil || got.Limits.MaxTranscodesTotal != 4 {
		t.Fatalf("import: %v %v", got.Limits, err)
	}
	// Later, the file no longer decides.
	cfg.Limits.MaxTranscodesTotal = 0
	if got, _ := effective(context.Background(), cfg, db, logger); got.Limits.MaxTranscodesTotal != 4 {
		t.Error("the file overrode the database")
	}
}

func TestFirstKey(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	setup := func(t *testing.T, dbExists bool) *config.Config {
		dir := t.TempDir()
		config.KeyFile = filepath.Join(dir, "secrets", "overfin.key")
		t.Cleanup(func() { config.KeyFile = "/secrets/overfin.key" })
		os.Mkdir(filepath.Dir(config.KeyFile), 0o700)
		cfg := &config.Config{Storage: config.Storage{Path: filepath.Join(dir, "overfin.db")}}
		if dbExists {
			os.WriteFile(cfg.Storage.Path, []byte("data"), 0o600)
		}
		return cfg
	}

	// A first start: the key is made, and kept for the next starts.
	cfg := setup(t, false)
	if err := firstKey(cfg, false, logger); err != nil || len(cfg.Secrets.Key) != config.MinKeyBytes {
		t.Fatalf("first start: %v", err)
	}
	if _, err := os.Stat(config.KeyFile); err != nil {
		t.Errorf("key file: %v", err)
	}

	// A database without its key: a lost key, never replaced quietly.
	cfg = setup(t, true)
	if err := firstKey(cfg, false, logger); err == nil || !strings.Contains(err.Error(), "-recover-tokens") {
		t.Errorf("existing database: %v", err)
	}
	if _, err := os.Stat(config.KeyFile); err == nil {
		t.Error("a key was made for an existing database")
	}
	// Unless that's what the operator is recovering from.
	if err := firstKey(cfg, true, logger); err != nil || cfg.Secrets.Key == nil {
		t.Errorf("recovering: %v", err)
	}
}

// The panel sets and removes the operator's TMDB token: tested by TMDB, kept
// sealed, and TMDB's data removed with it; discovery follows at once.
func TestSetTMDBToken(t *testing.T) {
	const token = "eyJhbGciOiJIUzI1NiJ9.eyJ0ZXN0Ijp0cnVlfQ.test-signature-for-overfin"
	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"success":false}`)
			return
		}
		io.WriteString(w, `{"success":true}`)
	}))
	defer tmdbSrv.Close()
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
	ctx := context.Background()
	if set, inEnv := g.TMDBToken(); set || inEnv {
		t.Fatalf("before: %v %v", set, inEnv)
	}
	if code := status(g, "/api/v1/discover"); code != 404 {
		t.Fatalf("discover before the token: %d", code)
	}
	if _, err := g.SetTMDBToken(ctx, "0123456789abcdef0123456789abcdef"); err == nil || !strings.Contains(err.Error(), "isn't a TMDB read access token") {
		t.Errorf("an API key: %v", err)
	}
	// The panel shows what's wrong as is.
	var plain admin.Problem
	if _, err := g.SetTMDBToken(ctx, "eyJhbGciOiJIUzI1NiJ9.eyJ3cm9uZyI6dHJ1ZX0.another-signature"); !errors.As(err, &plain) || !strings.Contains(err.Error(), "refuses") {
		t.Errorf("refused: %v", err)
	}
	if set, _ := g.TMDBToken(); set {
		t.Error("a refused token is used")
	}
	if _, err := g.SetTMDBToken(ctx, " "+token+"\n"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if set, _ := g.TMDBToken(); !set || g.tmdbSource() == nil || status(g, "/api/v1/discover") == 404 {
		t.Error("token not used")
	}
	if kept, _, _ := db.TMDBToken(ctx); kept != token {
		t.Errorf("kept %q", kept)
	}
	db.PutTitles(ctx, []store.Title{{Kind: "movie", TMDB: "1", Name: "x"}}, time.Now())
	if _, err := g.SetTMDBToken(ctx, ""); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if set, _ := g.TMDBToken(); set || status(g, "/api/v1/discover") != 404 {
		t.Error("removed token still used")
	}
	if _, ok, _ := db.TMDBToken(ctx); ok {
		t.Error("removed token still kept")
	}
	if ti, _ := db.TitleByTMDB(ctx, "movie", "1"); ti != nil {
		t.Error("TMDB's data kept after removing the token")
	}

	// TMDB's kept artwork that can't be removed: the token stays, in the
	// database and in what runs (the panel's Remove with it), and removing
	// it again once it can finishes.
	if _, err := g.SetTMDBToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	art := filepath.Join(dir, "artwork")
	os.MkdirAll(filepath.Join(art, "kept", "x"), 0o700)
	os.Chmod(art, 0o500)
	defer os.Chmod(art, 0o700)
	g.sh.images = &images.Pipeline{ArtworkDir: art}
	if _, err := g.SetTMDBToken(ctx, ""); err == nil {
		t.Error("artwork not removed, and no word of it")
	}
	if _, ok, _ := db.TMDBToken(ctx); !ok {
		t.Error("the token forgotten, its data not")
	}
	if set, _ := g.TMDBToken(); !set || g.tmdbSource() == nil {
		t.Error("the database keeps the token, but TMDB isn't used")
	}
	os.Chmod(art, 0o700)
	if _, err := g.SetTMDBToken(ctx, ""); err != nil {
		t.Errorf("removing again: %v", err)
	}
	if _, ok, _ := db.TMDBToken(ctx); ok {
		t.Error("removed again, still kept")
	}
	if set, _ := g.TMDBToken(); set {
		t.Error("removed again, still used")
	}
}

// The janitor ends idle playbacks with the gateway's own playback handler:
// keeping where an abandoned one stopped needs the whole of it (a bare one
// crashed Overfin).
func TestJanitorEndsIdlePlaybacks(t *testing.T) {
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
	sh := &shared{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), db: db, keys: k,
		images: images.New(1 << 20), tickets: playback.NewTickets(time.Hour)}
	g, err := newGateway(cfgPath, cfg, sh)
	if err != nil {
		t.Fatal(err)
	}
	// Half watched, then abandoned.
	now := time.Now()
	s := &playback.Stream{AccountID: "acct", ProfileID: "prof", ItemID: fmt.Sprintf("%032x", 1)}
	sh.tickets.Add(s, 0, now)
	sh.tickets.Progress(s, 300_000_000, false, now)
	g.current.Load().playback.EndIdle(now.Add(api.IdleTimeout + time.Minute))
	if len(sh.tickets.ForAccount("acct")) != 0 {
		t.Error("the idle playback is still there")
	}
	time.Sleep(200 * time.Millisecond) // what follows runs in the background
}
