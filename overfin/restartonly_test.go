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

// In oidc mode without site.url or [https], the site's address comes from
// oidc.redirect_url: a reload changing it changed the site's address
// (federation announces a move; notices keep the old one), though a
// site.url change needs a restart.
func TestRestartOnlySiteAddressFromRedirect(t *testing.T) {
	old := &config.Config{Identity: config.Identity{Mode: "oidc"},
		OIDC: config.OIDC{Issuer: "https://id.example.org", RedirectURL: "https://a.example.org/api/v1/auth/callback"}}
	n := *old
	n.OIDC.RedirectURL = "https://b.example.org/api/v1/auth/callback"
	if siteURL(old) != siteURL(&n) && len(restartOnly(old, &n)) == 0 {
		t.Errorf("site address %s -> %s taken by a reload", siteURL(old), siteURL(&n))
	}
}

// With Pocket ID, what Overfin gave Pocket ID (its OIDC client's ID,
// secret and callback, the required group) changed by a reload is given
// again (pocketIDChanged), not refused.
func TestPocketIDChanged(t *testing.T) {
	base := func() *config.Config {
		return &config.Config{Identity: config.Identity{Mode: "oidc"},
			Connector: config.Connector{Kind: "pocketid", URL: "https://id.example.org"},
			OIDC:      config.OIDC{Issuer: "https://id.example.org", ClientID: "overfin", RedirectURL: "https://m.example.org/api/v1/auth/callback"},
			Secrets:   config.Secrets{OIDCClientSecret: "s1"}}
	}
	for name, change := range map[string]func(*config.Config){
		"OVERFIN_OIDC_CLIENT_SECRET": func(c *config.Config) { c.Secrets.OIDCClientSecret = "s2" },
		"oidc.client_id":             func(c *config.Config) { c.OIDC.ClientID = "other" },
		"identity.required_group":    func(c *config.Config) { c.Identity.RequiredGroup = "media" },
		"oidc.redirect_url":          func(c *config.Config) { c.OIDC.RedirectURL = "https://m.example.org/x/api/v1/auth/callback" },
	} {
		old, n := base(), base()
		change(n)
		if got := restartOnly(old, n); len(got) != 0 {
			t.Errorf("%s: restart only (%v)", name, got)
		}
		if !pocketIDChanged(old, n) {
			t.Errorf("%s changed with Pocket ID: not given again", name)
		}
	}
	if old := base(); pocketIDChanged(old, base()) {
		t.Error("nothing changed, given again")
	}
}
