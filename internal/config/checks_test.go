package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// logout_url must be "a path or an https:// URL": "//host" is a
// network-path reference (another site), and "https://" alone has no host.
func TestLogoutURLNetworkPath(t *testing.T) {
	for _, u := range []string{"//evil.example/x", "/\\evil.example", "https://"} {
		_, err := Load(writeFile(t, goodFile+"logout_url = \""+strings.ReplaceAll(u, `\`, `\\`)+"\"\n"), env(goodEnv()))
		if err == nil {
			t.Errorf("identity.logout_url = %q accepted", u)
		}
	}
}

// A corrupt generated key file was reported as OVERFIN_SECRET_KEY's
// fault, a variable the operator never set.
func TestKeyFileErrorNamesVariable(t *testing.T) {
	old := KeyFile
	t.Cleanup(func() { KeyFile = old })
	KeyFile = filepath.Join(t.TempDir(), "overfin.key")
	if err := os.WriteFile(KeyFile, []byte("not base64!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(writeFile(t, goodFile), env(map[string]string{}))
	if err == nil {
		t.Fatal("corrupt key file accepted")
	}
	if strings.Contains(err.Error(), "OVERFIN_SECRET_KEY") && !strings.Contains(err.Error(), KeyFile) {
		t.Errorf("error blames the unset variable, not the file: %v", err)
	}
}

// site.url with a port but no host name.
func TestSiteURLNoHostName(t *testing.T) {
	_, err := Load(writeFile(t, "[site]\nurl = \"https://:443\"\n"), env(goodEnv()))
	if err == nil {
		t.Error(`site.url = "https://:443" accepted`)
	}
}

// oidc.redirect_url with a fragment or userinfo (RFC 6749 3.1.2: no fragment).
func TestRedirectURLFragment(t *testing.T) {
	for _, r := range []string{"https://media.example.org/api/v1/auth/callback#x", "https://u:p@media.example.org/api/v1/auth/callback"} {
		f := oidcFile + "[oidc]\nissuer = \"https://auth.example.org/\"\nclient_id = \"overfin\"\nredirect_url = \"" + r + "\"\n"
		e := goodEnv()
		e["OVERFIN_OIDC_CLIENT_SECRET"] = "s"
		if _, err := Load(writeFile(t, f), env(e)); err == nil {
			t.Errorf("oidc.redirect_url = %q accepted", r)
		}
	}
}

// A text setting is "a line of up to 2048 characters": bytes were counted.
func TestModuleTextCountsBytes(t *testing.T) {
	s := Setting{Key: "k", Text: true}
	if !s.allows(strings.Repeat("é", 1500)) {
		t.Error("1500 characters refused as more than 2048")
	}
}
