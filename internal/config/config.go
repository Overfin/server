// Package config loads and validates Overfin's configuration.
//
// Settings come from a TOML file. Secrets never do: they come from
// environment variables, or from files named by NAME_FILE variables (the
// Docker secrets convention). The secret key may also be one Overfin
// generated itself, in KeyFile. Anything unknown or invalid stops Overfin
// at startup instead of being guessed at.
package config

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/msfp-io/msfp-go/wire"

	"github.com/overfin/server/internal/private"
)

// Config is the whole configuration. Field tags give the TOML key names.
type Config struct {
	Identity Identity `toml:"identity"`
	Storage  Storage  `toml:"storage"`
	Limits   Limits   `toml:"limits"`
	Wishes   Wishes   `toml:"wishes"`
	// Modules holds the modules' own settings: module name, then setting.
	Modules   map[string]map[string]string `toml:"modules"`
	OIDC      OIDC                         `toml:"oidc"`
	Admin     Admin                        `toml:"admin"`
	Connector Connector                    `toml:"connector"`
	Site      Site                         `toml:"site"`
	Mail      Mail                         `toml:"mail"`
	HTTPS     HTTPS                        `toml:"https"`
	// Federation is how Overfin connects to its paired servers.
	Federation Federation `toml:"federation"`

	// FeaturesInFile reports whether the file held feature settings
	// (limits, plugins, wishes, modules). Those live in the
	// database now; the file's are only read to fill an empty one.
	FeaturesInFile bool `toml:"-"`

	// Secrets, loaded from the environment, never from the file.
	Secrets Secrets `toml:"-"`
}

type Identity struct {
	// Mode is "managed" (the default: Overfin signs people in itself, with
	// their email and a password), "oidc" (Overfin logs users in with the
	// [oidc] provider). Visitors come through the gateway,
	// which gives their address: no identity header and no forwarded
	// address is ever read.
	Mode string `toml:"mode"`
	// RequiredGroup, when set, is the group a user must be in to be
	// provisioned.
	RequiredGroup string `toml:"required_group"`
	// LogoutURL is where users go to also leave the identity provider,
	// for example "/outpost.goauthentik.io/sign_out" with Authentik.
	LogoutURL string `toml:"logout_url"`
}

// OIDC is Overfin's client registration at the identity provider. It logs
// users in (identity mode "oidc") and confirms fresh logins before
// destructive actions (step-up, in any mode). Off unless Issuer is set.
type OIDC struct {
	// Issuer is the provider's issuer URL, exactly as it states it.
	Issuer   string `toml:"issuer"`
	ClientID string `toml:"client_id"`
	// RedirectURL is this site's callback, registered at the provider:
	// "https://<site>/api/v1/auth/callback".
	RedirectURL string `toml:"redirect_url"`
	// Dial, when set, is the "host:port" Overfin connects to for the
	// provider, instead of what DNS says (TLS is still checked against the
	// issuer's name).
	Dial string `toml:"dial"`
	// FreshForMinutes is how long a confirmed login stays fresh for
	// step-up.
	FreshForMinutes int `toml:"fresh_for_minutes"`
	// RecheckMinutes is how often a login is confirmed again with the
	// provider: a user disabled there is out within that time.
	RecheckMinutes int `toml:"recheck_minutes"`
	// GroupsClaim is the ID token claim listing groups, used with
	// identity.required_group.
	GroupsClaim string `toml:"groups_claim"`
}

// Enabled reports whether an OpenID Connect provider is configured.
func (o OIDC) Enabled() bool { return o.Issuer != "" }

// seerrLines refuses a file still set up for Seerr, whose support was
// removed (2026-11-24), naming the lines to delete.
func seerrLines(meta toml.MetaData, wishesTo string) error {
	var lines []string
	if wishesTo == "seerr" {
		lines = append(lines, `wishes.to = "seerr"`)
	}
	if meta.IsDefined("wishes", "per_day") {
		lines = append(lines, "wishes.per_day")
	}
	if len(lines) == 0 {
		return nil
	}
	return fmt.Errorf("config: Overfin no longer supports Seerr: delete %s from the file (without wishes.to, wishes go nowhere)",
		strings.Join(lines, " and "))
}

// Wishes are the wishlists' settings (ROADMAP: "Wishlists, replacing
// requests").
type Wishes struct {
	// To is where wished titles go: "" (nowhere: no wishlist is offered)
	// or "overtide". "overswell", Overtide's adding as a separate app
	// (2026-10-30 to 11-05), is read as "overtide".
	To string `toml:"to" json:"to"`
	// KeptDays is how long an arrived wish keeps its weight in the score
	// while the people who wished it haven't watched it.
	KeptDays int `toml:"kept_days" json:"keptDays"`
}

// Wishing values.
const (
	WishesToOvertide = "overtide"
	// wishesToOverswell is WishesToOvertide's former name.
	wishesToOverswell = "overswell"
)

// ModuleSettings are the settings each module declares.
var ModuleSettings = map[string][]Setting{}

// Setting is one of a module's settings. Without Choices, it's a switch:
// "on" or "off"; with Text, a line of text, empty by default.
type Setting struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Hint    string   `json:"hint,omitempty"`
	Choices []Choice `json:"choices,omitempty"`
	Text    bool     `json:"text,omitempty"`
}

// Choice is one value a setting can take.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// fallback is the setting's default: its first choice, "" for text, or
// "off".
func (s Setting) fallback() string {
	if s.Text {
		return ""
	}
	if len(s.Choices) == 0 {
		return "off"
	}
	return s.Choices[0].Value
}

// allows reports whether v is one of the setting's values: for text, a
// line of up to 2048 characters.
func (s Setting) allows(v string) bool {
	if s.Text {
		return utf8.RuneCountInString(v) <= 2048 && !strings.ContainsFunc(v, unicode.IsControl)
	}
	if len(s.Choices) == 0 {
		return v == "on" || v == "off"
	}
	return slices.ContainsFunc(s.Choices, func(c Choice) bool { return c.Value == v })
}

// RegisterModule makes a compiled-in module's settings known to the
// configuration. Call it before loading the configuration.
func RegisterModule(name string, settings []Setting) {
	ModuleSettings[name] = settings
}

// Features are the settings the control panel switches on and off. They
// live in the database and apply at once.
type Features struct {
	Limits  Limits                       `json:"limits"`
	Wishes  Wishes                       `json:"wishes"`
	Modules map[string]map[string]string `json:"modules"`
}

// Features returns the configuration's feature settings.
func (c *Config) Features() Features {
	f := Features{Limits: c.Limits, Wishes: c.Wishes, Modules: c.Modules}
	f.Modules = make(map[string]map[string]string, len(c.Modules))
	for name, values := range c.Modules {
		f.Modules[name] = maps.Clone(values)
	}
	return f
}

// DefaultFeatures are the feature settings of a new instance: everything
// optional off.
func DefaultFeatures() Features {
	d := defaults()
	return d.Features()
}

// WithFeatures returns a copy of the configuration with other feature
// settings, validated together with the rest.
func (c *Config) WithFeatures(f Features) (*Config, error) {
	n := *c
	n.Limits, n.Wishes, n.Modules = f.Limits, f.Wishes, f.Modules
	if err := n.validate(); err != nil {
		return nil, err
	}
	return &n, nil
}

// DefaultPanelListen is the control panel's address unless admin.listen
// says.
const DefaultPanelListen = ":8081"

// Admin is Overfin's control panel and setup wizard: on the backend's own
// listener, for private addresses only, never on the internet (SECURITY.md
// rule 129). It has its own login, whatever sign-in the site uses.
type Admin struct {
	// Listen is the panel's address, ":8081" by default, in a container
	// whose port is published on a private address only.
	Listen string `toml:"listen"`
	// Group, in oidc mode, is the identity provider group whose members
	// are the site's admins.
	Group string `toml:"group"`
	// TLSCert and TLSKey, when set, serve the panel over HTTPS.
	TLSCert string `toml:"tls_cert"`
	TLSKey  string `toml:"tls_key"`
}

// Connector is the identity provider's own API: Pocket ID's login client,
// groups and sign-up links, and the people -import-people reads. Off
// unless Kind is set.
type Connector struct {
	// Kind is the provider: "authentik" or "pocketid".
	Kind string `toml:"kind"`
	// URL is the provider's address, e.g. "https://auth.example.org".
	URL string `toml:"url"`
	// Dial, when set, is the "host:port" to connect to instead of what DNS
	// says (TLS is still checked against the URL's name).
	Dial string `toml:"dial"`
	// FirstAdmin, with Pocket ID, is an email: when Pocket ID has nobody
	// yet, Overfin makes this person its admin, in the admin group.
	FirstAdmin string `toml:"first_admin"`
}

// emailPattern is an email Pocket ID also takes as a username: letters,
// digits, dots, hyphens and underscores, 50 characters at most.
var emailPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_.-]*[A-Za-z0-9])?@[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?\.[A-Za-z]{2,}$`)

// HTTPS is the domain the gateway serves HTTPS for, with a certificate it
// gets from Let's Encrypt (OVERFIN_DOMAIN, given to both): the site's
// address, https://Domain, unless site.url says otherwise.
type HTTPS struct {
	// Domain is the site's name, e.g. "media.example.org".
	Domain string `toml:"domain"`
}

// Enabled reports whether the gateway serves HTTPS for a domain.
func (h HTTPS) Enabled() bool { return h.Domain != "" }

// domainPattern is a DNS name with at least two labels: letters, digits and
// hyphens.
var domainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// Mail is the SMTP server Overfin sends its emails through (invitations,
// address confirmations, password resets). Off unless Host is set, here or
// in the control panel; a Host here wins.
type Mail struct {
	Host string `toml:"host" json:"host"`
	// Port defaults to 587 (465 with TLS = "tls", 25 with "none").
	Port int `toml:"port" json:"port"`
	// TLS is "starttls" (the default), "tls", or "none" (a relay on the
	// local network only: no password is sent then).
	TLS string `toml:"tls" json:"tls"`
	// From is the sender: "address" or "Name <address>".
	From string `toml:"from" json:"from"`
	// Username, when set, signs in to the SMTP server with
	// OVERFIN_MAIL_PASSWORD.
	Username string `toml:"username" json:"username"`
}

// Enabled reports whether an SMTP server is configured.
func (m Mail) Enabled() bool { return m.Host != "" }

// Check says what's wrong with an SMTP server's settings, if anything.
func (m Mail) Check() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if m.Host == "" || strings.ContainsAny(m.Host, "/: \t\r\n") && net.ParseIP(m.Host) == nil {
		add("mail.host must be the SMTP server's name or address")
	}
	if m.TLS != "starttls" && m.TLS != "tls" && m.TLS != "none" {
		add("mail.tls must be \"starttls\", \"tls\" or \"none\", got %q", m.TLS)
	}
	if m.Port < 1 || m.Port > 65535 {
		add("mail.port must be a port number")
	}
	if a, err := mail.ParseAddress(m.From); err != nil || !strings.Contains(a.Address, "@") {
		add("mail.from must be an email address, or \"Name <address>\"")
	}
	if m.TLS == "none" && m.Username != "" {
		add("mail.username needs TLS: a password is never sent unencrypted")
	}
	return errors.Join(errs...)
}

// Defaults fills in the TLS mode and the port when they're left out.
func (m *Mail) Defaults() {
	m.TLS = cmp.Or(m.TLS, "starttls")
	if m.Port == 0 {
		m.Port = cmp.Or(map[string]int{"tls": 465, "none": 25}[m.TLS], 587)
	}
}

// Enabled reports whether a connector is configured.
func (c Connector) Enabled() bool { return c.Kind != "" }

// Site is what Overfin serves besides the API, at the site's root, to
// logged-in visitors only.
type Site struct {
	// Serve is "builtin" (overfin-web, Overfin's own client: the default),
	// the absolute path of a folder holding your own client, or "none" (the
	// site is served elsewhere; Overfin only answers /api/).
	Serve string `toml:"serve"`
	// CSP is the Content-Security-Policy of the site's files. The default
	// fits overfin-web; your own client may need more sources.
	CSP string `toml:"csp"`
	// SPAFallback serves index.html for paths that aren't files, as
	// single-page apps with their own routing need. The built-in client
	// always gets it.
	SPAFallback bool `toml:"spa_fallback"`
	// URL is the site's public address, e.g. "https://media.example.org".
	// Emails' links (invitations, confirmations, resets) point to it; with
	// [https], it's https://<domain> unless set.
	URL string `toml:"url"`
	// Certificates are the pins of the certificates the site's address
	// serves, named to paired servers so that they accept one no public
	// authority issued (SHA-256 of its public key, base64url without
	// padding). Empty, the default: Overfin connects to its own address
	// and reads it there.
	Certificates []string `toml:"certificates"`
	// Demo is demo mode, for a public demo whose accounts visitors share:
	// nobody changes a password, deletes an account, changes or adds
	// profiles or their PINs, the account's language, or signs other
	// devices out; the wishlist is offered, its wishes going nowhere.
	// Restart to change it.
	Demo bool `toml:"demo"`
	// DemoEmail and DemoPassword fill the sign-in page's fields in demo
	// mode: the shared account's, so visitors just sign in. Ignored
	// without Demo. Restart to change them.
	DemoEmail    string `toml:"demo_email"`
	DemoPassword string `toml:"demo_password"`
}

// DefaultCSP is the site's Content-Security-Policy unless the operator sets
// one: everything from the site itself, nothing embedded elsewhere.
const DefaultCSP = "default-src 'self'; img-src 'self' data:; media-src 'self' blob:; worker-src 'self' blob:; " +
	"connect-src 'self'; style-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; " +
	"form-action 'self'; frame-ancestors 'none'"

// Federation is how Overfin connects to the servers it's paired with.
type Federation struct {
	// AllowLoopback lets Overfin connect to a paired server on loopback
	// addresses (127.0.0.0/8, ::1): one on the same machine. Off, the
	// default: an address a peer gives never reaches this machine itself
	// (SECURITY.md rule 136). Link-local addresses, a cloud's metadata
	// service among them, stay refused either way.
	AllowLoopback bool `toml:"allow_loopback"`
	// TestPlainHTTP lets this server pair over plain http: its own
	// address, and the addresses in codes and pairing requests, may be
	// http://. For testing two servers on one machine only: MSFP is HTTPS
	// only (its core, section 3.1, leaves this to an implementation's
	// tests), so a server in use keeps it off, the default.
	TestPlainHTTP bool `toml:"test_plain_http"`
	// Discovery serves MSFP's discovery document at /.well-known/msfp
	// (MSFP core section 11): where this server's federation calls are,
	// for servers that look. Off, the default: a server that serves it
	// tells anyone it federates; Overfin's calls are where every peer
	// looks first anyway.
	Discovery bool `toml:"discovery"`
	// BurnIn lets paired servers' viewers have a subtitle burned into the
	// picture of a transcode (MSFP's burnSubtitle). Off, the default:
	// Overfin's own players never get one (SECURITY.md rule 17), and this
	// release burns none (a paired server asking is refused).
	BurnIn bool `toml:"burn_in"`
}

type Storage struct {
	// Path is the database file.
	Path string `toml:"path"`
}

type Limits struct {
	// MaxTranscodesTotal caps playbacks that re-encode the video, on the
	// whole server; 0 means no cap. Remuxes aren't counted.
	MaxTranscodesTotal int `toml:"max_transcodes_total" json:"maxTranscodesTotal"`
	// MaxBitrateKbps caps every stream; 0 means no cap.
	MaxBitrateKbps int `toml:"max_bitrate_kbps" json:"maxBitrateKbps"`
	// PeerTranscodeReserve is how many of the server's transcodes paired
	// servers can never take, together: kept for this server's own people
	// (with MaxTranscodesTotal; 0 keeps none).
	PeerTranscodeReserve int `toml:"peer_transcode_reserve" json:"peerTranscodeReserve"`
	// PINAttempts is how many wrong PINs in a row lock a profile.
	PINAttempts int `toml:"pin_attempts" json:"pinAttempts"`
	// OnLimit is what happens when an account starts one stream too many:
	// "replace-oldest" (the default) or "refuse".
	OnLimit string `toml:"on_limit" json:"onLimit"`
	// OriginalFile is whether this server's players may get a version's
	// file itself (its bytes as they are: saved too, by anyone who plays
	// it): "on" (the default) or "off", then they get it remuxed or
	// converted. Paired servers' viewers go by MSFP's file delivery and
	// their pairing's limits.
	OriginalFile string `toml:"original_file" json:"originalFile"`
}

type Secrets struct {
	// Key encrypts tokens and keys PIN hashes, cursors and log IDs. It's
	// nil when none was given and KeyFile doesn't exist yet: Overfin then
	// generates one, on a first start only (GenerateKey).
	Key []byte
	// OIDCClientSecret is the client secret at the identity provider,
	// required only with [oidc].
	OIDCClientSecret string
	// ConnectorToken is the identity provider API token, required only
	// with [connector].
	ConnectorToken string
	// MailPassword is the SMTP server's password, with mail.username.
	MailPassword string
	// TMDBToken is the operator's TMDB read access token, when the
	// environment gives it; otherwise the setup page or the control panel
	// saves it in the database.
	TMDBToken string
}

// MinKeyBytes is the minimum length of the secret key.
const MinKeyBytes = 32

// defaults returns the settings used when the file leaves them out.
func defaults() Config {
	return Config{
		Storage: Storage{Path: "/data/overfin.db"},
		// No default identity headers: they depend on the proxy, and naming
		// them explicitly avoids trusting the wrong one by accident.
		Identity: Identity{Mode: "managed"},
		Limits: Limits{
			MaxTranscodesTotal:   4,
			PeerTranscodeReserve: 1,
			PINAttempts:          5,
			OnLimit:              "replace-oldest",
			OriginalFile:         "on",
		},
		OIDC:   OIDC{FreshForMinutes: 5, RecheckMinutes: 10, GroupsClaim: "groups"},
		Wishes: Wishes{KeptDays: 60},
		Site:   Site{Serve: "builtin", CSP: DefaultCSP},
	}
}

// Load reads the file at path, applies defaults, loads secrets from the
// environment and validates everything. An empty path means no file: the
// defaults alone. getenv is usually os.Getenv; tests pass their own.
//
// plainSiteURL is site.url with its host in lower case and without its
// scheme's own port ("https://Media.example.org:443" is
// "https://media.example.org"), as browsers name the site's origin. One
// that isn't an address alone stays as written, for Check to refuse.
func plainSiteURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.HasPrefix(s, u.Scheme+"://") ||
		u.User != nil || u.Hostname() == "" || strings.ContainsAny(s, "?#") {
		return s
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return u.Scheme + "://" + host + u.EscapedPath()
}

// One setting may also come from the environment, for a start without a
// file: OVERFIN_DOMAIN, the domain the gateway serves HTTPS for (the
// file's https.domain wins).
func Load(path string, getenv func(string) string) (*Config, error) {
	cfg := defaults()

	var meta toml.MetaData
	if path != "" {
		var err error
		if meta, err = toml.DecodeFile(path, &cfg); err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
	}
	if cfg.HTTPS.Domain == "" {
		cfg.HTTPS.Domain = strings.TrimSpace(getenv("OVERFIN_DOMAIN"))
	}
	// The panel is always on, at ":8081" unless the file says.
	cfg.Admin.Listen = cmp.Or(cfg.Admin.Listen, DefaultPanelListen)
	cfg.Site.URL = plainSiteURL(cfg.Site.URL)
	if cfg.HTTPS.Enabled() {
		cfg.HTTPS.Domain = strings.ToLower(strings.TrimSuffix(cfg.HTTPS.Domain, "."))
		if cfg.Site.URL == "" {
			cfg.Site.URL = "https://" + cfg.HTTPS.Domain
		}
	}
	if err := seerrLines(meta, cfg.Wishes.To); err != nil {
		return nil, err
	}
	// A misspelled key would otherwise be silently ignored. The
	// [plugins] of files from when features could be switched off are
	// passed over.
	var unknown []string
	for _, k := range meta.Undecoded() {
		if len(k) > 0 && k[0] != "plugins" {
			unknown = append(unknown, k.String())
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("config: unknown keys: %s", strings.Join(unknown, ", "))
	}

	for _, section := range []string{"limits", "wishes", "modules"} {
		if meta.IsDefined(section) {
			cfg.FeaturesInFile = true
		}
	}

	if err := loadSecrets(&cfg.Secrets, getenv); err != nil {
		return nil, err
	}
	if cfg.Connector.Enabled() {
		s, err := secret("OVERFIN_CONNECTOR_TOKEN", getenv)
		if err != nil {
			return nil, err
		}
		cfg.Secrets.ConnectorToken = s
	}
	if cfg.OIDC.Enabled() {
		s, err := secret("OVERFIN_OIDC_CLIENT_SECRET", getenv)
		if err != nil {
			return nil, err
		}
		cfg.Secrets.OIDCClientSecret = s
	}
	if cfg.Mail.Username != "" {
		s, err := secret("OVERFIN_MAIL_PASSWORD", getenv)
		if err != nil {
			return nil, err
		}
		cfg.Secrets.MailPassword = s
	}
	if m := &cfg.Mail; m.Enabled() {
		m.Defaults()
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func loadSecrets(s *Secrets, getenv func(string) string) error {
	tmdbToken, err := secret("OVERFIN_TMDB_TOKEN", getenv)
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	s.TMDBToken = tmdbToken

	from := "OVERFIN_SECRET_KEY"
	encoded, err := secret(from, getenv)
	if errors.Is(err, errMissing) {
		// No key given: the one Overfin generated, if there's one yet.
		b, err := os.ReadFile(KeyFile)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("config: reading the secret key: %w", err)
		}
		encoded, from = strings.TrimSpace(string(b)), "the secret key in "+KeyFile
	} else if err != nil {
		return err
	}
	key, err := decodeKey(from, encoded)
	if err != nil {
		return err
	}
	s.Key = key
	return nil
}

// logoutURL says whether u is a path on this site ("//host" and "/\host"
// are other sites, as browsers read them) or an https URL with a host.
func logoutURL(u string) bool {
	if strings.HasPrefix(u, "/") {
		return !strings.HasPrefix(u, "//") && !strings.HasPrefix(u, "/\\")
	}
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "https" && strings.HasPrefix(u, "https://") && p.Hostname() != ""
}

// KeyFile is where Overfin keeps the secret key it generated itself, when
// none is given: its own folder (a volume of its own in Docker), apart from
// the database it protects, so a copy of the data never carries its key.
// OVERFIN_KEY_FILE places it elsewhere.
var KeyFile = "/secrets/overfin.key"

// decodeKey reads a secret key, from where it was given (from: the
// variable, or the file Overfin generated it in).
func decodeKey(from, encoded string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("config: %s must be base64", from)
	}
	if len(key) < MinKeyBytes {
		return nil, fmt.Errorf("config: %s must decode to at least %d bytes", from, MinKeyBytes)
	}
	return key, nil
}

// GenerateKey makes a new secret key and writes it to KeyFile, readable by
// Overfin's user only. It never replaces a file already there. Callers make
// sure it's a first start: a new key can't open existing data.
func GenerateKey() ([]byte, error) {
	key := make([]byte, MinKeyBytes)
	rand.Read(key)
	f, err := os.OpenFile(KeyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("config: creating the secret key: %w", err)
	}
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(KeyFile)
		return nil, fmt.Errorf("config: writing the secret key: %w", err)
	}
	return key, nil
}

// errMissing: neither NAME nor NAME_FILE is set.
var errMissing = errors.New("is required")

// secret reads a required secret from NAME, or from the file named by
// NAME_FILE. Error messages name the variable but never echo its value.
func secret(name string, getenv func(string) string) (string, error) {
	value := getenv(name)
	file := getenv(name + "_FILE")
	switch {
	case value != "" && file != "":
		return "", fmt.Errorf("config: set %s or %s_FILE, not both", name, name)
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("config: reading %s_FILE: %w", name, err)
		}
		value = strings.TrimSpace(string(b))
		if value == "" {
			return "", fmt.Errorf("config: %s_FILE names an empty file", name)
		}
	}
	if value == "" {
		return "", fmt.Errorf("config: %s %w", name, errMissing)
	}
	return value, nil
}

func (c *Config) validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("config: "+format, args...))
	}

	for _, pin := range c.Site.Certificates {
		if !wire.ValidPin(pin) {
			add("site.certificates: %q isn't a certificate's pin (base64url of the SHA-256 of its public key, 43 characters)", pin)
		}
	}
	if len(c.Site.Certificates) > 8 {
		add("site.certificates: 8 at most")
	}

	switch c.Identity.Mode {
	case "managed":
		if c.OIDC.Enabled() {
			add("[oidc] is for identity.mode = \"oidc\": with managed sign-in, Overfin confirms logins itself")
		}
		if c.Identity.RequiredGroup != "" {
			add("identity.required_group needs groups from an identity provider; managed sign-in has none")
		}
	case "oidc":
		if !c.OIDC.Enabled() {
			add("identity.mode = \"oidc\" needs the [oidc] section")
		}
	case "anonymous":
		add("identity.mode = \"anonymous\" is gone: nobody could use a server without sign-in; " +
			"use \"managed\" (the default) or \"oidc\"")
	case "forwardauth":
		add("identity.mode = \"forwardauth\" is gone: visitors reach Overfin through its gateway, headers and all, " +
			"so a proxy's identity headers can't be believed; use \"managed\" (the default) or \"oidc\"")
	default:
		add("identity.mode must be \"managed\" or \"oidc\", got %q", c.Identity.Mode)
	}

	if o := c.OIDC; o.Enabled() {
		if u, err := url.Parse(o.Issuer); err != nil || u.Scheme != "https" || u.Hostname() == "" {
			add("oidc.issuer must be an https URL")
		}
		if o.ClientID == "" {
			add("oidc.client_id is required")
		}
		if u, err := url.Parse(o.RedirectURL); err != nil || u.Scheme != "https" || u.Hostname() == "" ||
			u.Path != "/api/v1/auth/callback" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil {
			add("oidc.redirect_url must be https://<your site>/api/v1/auth/callback")
		}
		if o.Dial != "" {
			if _, _, err := net.SplitHostPort(o.Dial); err != nil {
				add("oidc.dial must be host:port")
			}
		}
		if o.FreshForMinutes < 1 || o.FreshForMinutes > 60 {
			add("oidc.fresh_for_minutes must be between 1 and 60")
		}
		if o.RecheckMinutes < 1 || o.RecheckMinutes > 60 {
			add("oidc.recheck_minutes must be between 1 and 60")
		}
		if c.Identity.RequiredGroup != "" && o.GroupsClaim == "" && c.Identity.Mode == "oidc" {
			add("oidc.groups_claim is required when identity.required_group is set")
		}
	}

	if c.Wishes.To == wishesToOverswell {
		c.Wishes.To = WishesToOvertide
	}
	if c.Wishes.To != "" && c.Wishes.To != WishesToOvertide {
		add("wishes.to must be \"\" or \"overtide\", got %q", c.Wishes.To)
	}
	if c.Wishes.KeptDays < 1 || c.Wishes.KeptDays > 365 {
		add("wishes.kept_days must be between 1 and 365")
	}
	c.settleModules(add)

	a := c.Admin
	if c.Identity.Mode == "managed" && (a.Group != "" || a.TLSCert != "" || a.TLSKey != "") {
		add("with managed sign-in, [admin] takes only listen (the panel on a private listener of its own)")
	}
	if host, _, err := net.SplitHostPort(a.Listen); err != nil {
		add("admin.listen must be host:port, e.g. \":8081\"")
	} else if ip, err := netip.ParseAddr(host); host != "" && (err != nil || !private.Addr(ip)) {
		add("admin.listen must be a private address, or none (\":8081\"): the panel is never on the internet")
	}
	if (a.TLSCert == "") != (a.TLSKey == "") {
		add("admin.tls_cert and admin.tls_key go together")
	}

	switch s := c.Site; {
	case s.Serve == "builtin" || s.Serve == "none":
	case !filepath.IsAbs(s.Serve):
		add("site.serve must be \"builtin\", \"none\" or a folder's absolute path, got %q", s.Serve)
	default:
		if fi, err := os.Stat(s.Serve); err != nil || !fi.IsDir() {
			add("site.serve: %q isn't a folder Overfin can read", s.Serve)
		}
	}
	if s := c.Site.CSP; s == "" || len(s) > 2048 || strings.ContainsAny(s, "\r\n\x00") {
		add("site.csp must be a single line, 1 to 2048 characters")
	}
	if s := c.Site.URL; s != "" {
		// The scheme as written, in lower case: what's served reads it so
		// (HTTPS cookies, HSTS), and "HTTPS://" would turn them off.
		if u, err := url.Parse(s); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
			!strings.HasPrefix(s, u.Scheme+"://") ||
			u.User != nil || (u.Path != "" && u.Path != "/") || strings.ContainsAny(s, "?#") {
			add("site.url must be the site's address alone, e.g. \"https://media.example.org\"")
		}
	}

	if h := c.HTTPS; h.Enabled() {
		if !domainPattern.MatchString(h.Domain) || len(h.Domain) > 253 {
			add("https.domain must be a domain name, e.g. \"media.example.org\", got %q", h.Domain)
		}
		if u, err := url.Parse(c.Site.URL); err == nil && (u.Scheme != "https" || !strings.EqualFold(u.Host, h.Domain)) {
			add("site.url must be https://%s, the domain the gateway serves HTTPS for", h.Domain)
		}
	}
	if m := c.Mail; m.Enabled() {
		if err := m.Check(); err != nil {
			add("%v", err)
		}
	} else if c.Mail != (Mail{}) {
		add("mail.host is required to send emails")
	}

	if cn := c.Connector; cn.Enabled() {
		if cn.Kind != "authentik" && cn.Kind != "pocketid" {
			add("connector.kind must be \"authentik\" or \"pocketid\", got %q", cn.Kind)
		}
		if u, err := url.Parse(cn.URL); err != nil || u.Scheme != "https" || u.Host == "" {
			add("connector.url must be the provider's https:// address")
		}
		if cn.Dial != "" {
			if _, _, err := net.SplitHostPort(cn.Dial); err != nil {
				add("connector.dial must be host:port")
			}
		}
		if e := cn.FirstAdmin; e != "" && (cn.Kind != "pocketid" || len(e) > 50 || !emailPattern.MatchString(e)) {
			add("connector.first_admin is an email (letters, digits, dots, hyphens, underscores; 50 characters at most), with kind = \"pocketid\" only")
		}
	}

	if c.Storage.Path == "" {
		add("storage.path must not be empty")
	}

	if u := c.Identity.LogoutURL; u != "" && !logoutURL(u) {
		add("identity.logout_url must be a path or an https:// URL")
	}
	if c.Limits.PINAttempts < 3 || c.Limits.PINAttempts > 10 {
		add("limits.pin_attempts must be between 3 and 10")
	}
	if c.Limits.MaxTranscodesTotal < 0 {
		add("limits.max_transcodes_total must not be negative")
	}
	if c.Limits.PeerTranscodeReserve < 0 {
		add("limits.peer_transcode_reserve must not be negative")
	}
	if c.Limits.OriginalFile == "" {
		c.Limits.OriginalFile = "on" // saved before the switch existed
	}
	if c.Limits.OriginalFile != "on" && c.Limits.OriginalFile != "off" {
		add(`limits.original_file must be "on" or "off"`)
	}
	if c.Limits.OnLimit != "replace-oldest" && c.Limits.OnLimit != "refuse" {
		add("limits.on_limit must be \"replace-oldest\" or \"refuse\"")
	}
	if c.Limits.MaxBitrateKbps < 0 {
		add("limits.max_bitrate_kbps must not be negative")
	}

	// errors.Join reports every problem at once, not just the first.
	return errors.Join(errs...)
}

// settleModules checks the modules' settings and fills in the defaults, so
// every compiled-in module has all of its settings. Those of modules this
// build doesn't have are kept as they are, for a build that does.
func (c *Config) settleModules(add func(string, ...any)) {
	settled := make(map[string]map[string]string, len(c.Modules))
	for name, values := range c.Modules {
		if _, known := ModuleSettings[name]; !known {
			settled[name] = values
		}
	}
	for _, name := range slices.Sorted(maps.Keys(ModuleSettings)) {
		settings := ModuleSettings[name]
		values := c.Modules[name]
		for _, key := range slices.Sorted(maps.Keys(values)) {
			if !slices.ContainsFunc(settings, func(s Setting) bool { return s.Key == key }) {
				add("modules.%s: unknown setting %q", name, key)
			}
		}
		out := make(map[string]string, len(settings))
		for _, s := range settings {
			v, set := values[s.Key]
			switch {
			case !set:
				v = s.fallback()
			case !s.allows(v):
				add("modules.%s.%s: %q is not one of its values", name, s.Key, v)
			}
			out[s.Key] = v
		}
		if len(out) > 0 {
			settled[name] = out
		}
	}
	c.Modules = settled
}
