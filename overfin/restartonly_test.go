package overfin

import (
	"slices"
	"testing"

	"github.com/overfin/server/internal/config"
)

// A reload that changes a setting federation reads once, when it starts,
// is refused, as the others needing a restart are, rather than taken and
// not applied.
func TestRestartOnlyFederation(t *testing.T) {
	for name, change := range map[string]func(*config.Config){
		"site.certificates":          func(c *config.Config) { c.Site.Certificates = []string{"pin"} },
		"federation.allow_loopback":  func(c *config.Config) { c.Federation.AllowLoopback = true },
		"federation.test_plain_http": func(c *config.Config) { c.Federation.TestPlainHTTP = true },
		"federation.burn_in":         func(c *config.Config) { c.Federation.BurnIn = true },
		// Accepted by a reload, never applied.
		"identity.mode":           func(c *config.Config) { c.Identity.Mode = "oidc" },
		"OVERFIN_TMDB_TOKEN":      func(c *config.Config) { c.Secrets.TMDBToken = "rotated" },
		"[mail] added or removed": func(c *config.Config) { c.Mail = config.Mail{Host: "smtp.example.org", From: "a@example.org"} },
	} {
		old, new := &config.Config{}, &config.Config{}
		change(new)
		if got := restartOnly(old, new); !slices.Contains(got, name) {
			t.Errorf("%s: %v", name, got)
		}
	}
	old, new := &config.Config{}, &config.Config{}
	new.Federation.Discovery = true // applied on a reload
	if got := restartOnly(old, new); len(got) != 0 {
		t.Errorf("discovery: %v", got)
	}
	// Another server in [mail] applies on a reload.
	old.Mail = config.Mail{Host: "smtp.example.org", From: "a@example.org"}
	new.Mail = config.Mail{Host: "smtp2.example.org", From: "a@example.org"}
	new.Federation.Discovery = false
	if got := restartOnly(old, new); len(got) != 0 {
		t.Errorf("mail changed: %v", got)
	}
}
