package overfin

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/keys"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

func runCheck(t *testing.T, dbPath string, getenv func(string) string) (string, error) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "overfin.toml")
	content := strings.ReplaceAll(baseConfig, "%DB%", dbPath)
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := checkSetup(cfgPath, getenv, &out)
	return out.String(), err
}

func TestCheck(t *testing.T) {
	config.KeyFile = filepath.Join(t.TempDir(), "overfin.key")
	t.Cleanup(func() { config.KeyFile = "/secrets/overfin.key" })
	newDB := filepath.Join(t.TempDir(), "overfin.db")

	// A first start.
	out, err := runCheck(t, newDB, env("a"))
	if err != nil || strings.Contains(out, "FAIL") {
		t.Fatalf("a good setup failed (%v):\n%s", err, out)
	}
	for _, want := range []string{"secret key: set", "database: none yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if _, err := os.Stat(newDB); err == nil {
		t.Error("the check created the database")
	}

	// No key yet, and no database: it's a first start.
	noKey := func(name string) string {
		if name == "OVERFIN_SECRET_KEY" {
			return ""
		}
		return env("a")(name)
	}
	if out, err := runCheck(t, newDB, noKey); err != nil || !strings.Contains(out, "generates it on its first start") {
		t.Errorf("first start (%v):\n%s", err, out)
	}

	// A database made with key "a".
	ours := filepath.Join(t.TempDir(), "overfin.db")
	k, _ := keys.Derive([]byte(strings.Repeat("a", 32)))
	box, _ := seal.New(k.TokenEncryption)
	db, err := store.Open(context.Background(), ours, box)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CheckKey(context.Background(), k.Check); err != nil {
		t.Fatal(err)
	}
	db.Close()

	cases := []struct {
		name, db string
		getenv   func(string) string
		want     string
	}{
		{"its own key", ours, env("a"), "ok    secret key: it's the one this database was created with"},
		{"another key", ours, env("b"), "FAIL  secret key: it isn't the key this database was created with"},
		{"no key, existing database", ours, noKey, "FAIL  secret key: OVERFIN_SECRET_KEY isn't set"},
	}
	for _, tc := range cases {
		out, err := runCheck(t, tc.db, tc.getenv)
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s: missing %q in:\n%s", tc.name, tc.want, out)
		}
		if strings.HasPrefix(tc.want, "ok") && strings.Contains(out, "FAIL") {
			t.Errorf("%s: FAIL lines in:\n%s", tc.name, out)
		}
		if failed := strings.Contains(out, "FAIL"); failed != (err != nil) {
			t.Errorf("%s: FAIL lines but err = %v", tc.name, err)
		}
	}
	if _, err := os.Stat(config.KeyFile); err == nil {
		t.Error("the check generated a key")
	}
}

func TestCheckBadConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "overfin.toml")
	os.WriteFile(cfgPath, []byte("[admin]\nlisten = \"x\"\n[identity]\nmode = \"magic\"\n"), 0o600)
	var out bytes.Buffer
	if err := checkSetup(cfgPath, env("a"), &out); err == nil {
		t.Fatal("a bad configuration passed")
	}
	if n := strings.Count(out.String(), "FAIL"); n < 2 {
		t.Errorf("each problem should get its own line:\n%s", out.String())
	}
}
