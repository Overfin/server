package overfin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/connector"
	"github.com/overfin/server/internal/copies"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/emails"
	"github.com/overfin/server/internal/feature"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/gpu"
	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/keys"
	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/mail"
	"github.com/overfin/server/internal/marks"
	"github.com/overfin/server/internal/notices"
	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/pin"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/previews"
	"github.com/overfin/server/internal/proof"
	"github.com/overfin/server/internal/provision"
	"github.com/overfin/server/internal/ratings"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/server"
	"github.com/overfin/server/internal/site"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
	"github.com/overfin/server/internal/walk"
)

// shared is what lives for the whole run, across configuration reloads: the
// database, the keys, the image cache and the
// playbacks in progress.
type shared struct {
	// bg counts the run's background work (background): shutdown waits
	// for it before the databases close.
	bg     sync.WaitGroup
	logger *slog.Logger
	db     *store.Store
	// moduleDBs are the modules' own databases, by module name.
	moduleDBs map[string]*sql.DB
	keys      *keys.Keys
	images    *images.Pipeline
	previews  *previews.Keeper // nil unless Overfin makes previews itself
	walker    *walk.Walker
	// pruneIndex takes removed libraries out of the index.
	pruneIndex func(context.Context) error
	maker      *delivery.FFmpegMaker // nil without the image's ffmpeg
	copies     *copies.Keeper        // nil without the image's ffmpeg
	marks      *marks.Keeper         // nil without the image's ffmpeg
	// delivery carries out plays of the copy index's copies; nil with
	// copies.
	delivery *delivery.Executor
	tickets  *playback.Tickets
	// folders remembers which library items the index doesn't hold are in.
	// emails writes Overfin's emails, from its templates or the operator's.
	emails *emails.Writer
	// notices tells the operator about account events.
	notices *notices.Notifier
	// fedChanges counts federation's events, for the panel to wait on.
	fedChanges fedChanges
	// proof checks the sign-in pages' forms against scripts; one for the
	// whole run, so a check is used once whatever reloads.
	proof *proof.Checker
	// fed is federation, the MSFP engine, for the whole run.
	fed fedHost
	// tmdb is TMDB itself, with the operator's token: TMDB's data comes
	// from it alone, and without it there's none.
	tmdb *tmdb.Client
	// lists keeps discovery's lists from TMDB, in the background.
	lists *catalog.Lists
	// ratings keeps titles' certifications, in the background.
	ratings *ratings.Keeper
	// titles keeps what TMDB says about the library's titles, in the background.
	titles *catalog.Titles
	// texts keeps titles' texts in the other languages offered.
	texts *catalog.Texts
	// signIn and accounts are the sign-in's limits, and account creation's
	// locks and limits, for the whole run: each build's sign-in and
	// Provisioner use them, so a rebuild (a reload, a setting saved in the
	// panel, TMDB's token) lifts none (rules 23, 48, 87, 103). Made by
	// newGateway.
	signIn   *api.SignInLimits
	accounts *provision.Shared
	// searches limits searches per account, across reloads.
	searches *api.AccountLimiter
	lookups  *api.AccountLimiter
	// mail is the SMTP server emails go through, nil for none: the
	// configuration file's (mailInFile), or the control panel's.
	mail       atomic.Pointer[mail.Sender]
	mailInFile bool
}

// mailer is the SMTP server in effect, nil for none.
func (sh *shared) mailer() api.Mailer {
	if s := sh.mail.Load(); s != nil {
		return s
	}
	return nil // not a nil *mail.Sender: that wouldn't be a nil Mailer
}

// senderFor is the SMTP server with these settings.
func senderFor(m config.Mail, password string, db *store.Store) *mail.Sender {
	return &mail.Sender{Host: m.Host, Port: m.Port, TLS: m.TLS, From: m.From, Username: m.Username, Password: password,
		// With the operator's branding on, emails come from their site's
		// name.
		Name: func() string {
			if br, err := db.Branding(context.Background()); err == nil && br.On {
				return br.Name
			}
			return ""
		}}
}

// background runs f, the run's background work, counted in sh.bg.
func (sh *shared) background(f func()) {
	sh.bg.Add(1)
	go func() {
		defer sh.bg.Done()
		f()
	}()
}

// waitBackground waits for the background work, its context ended, to
// end: at most limit, false if some didn't.
func (sh *shared) waitBackground(limit time.Duration) bool {
	done := make(chan struct{})
	go func() {
		sh.bg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(limit):
		return false
	}
}

func newProvisioner(cfg *config.Config, sh *shared) *provision.Provisioner {
	p := &provision.Provisioner{
		Store:         sh.db,
		RequiredGroup: cfg.Identity.RequiredGroup,
		AdminGroup:    adminGroup(cfg),
		LogKey:        sh.keys.LogID,
		Logger:        sh.logger,
		Shared:        sh.accounts,
	}
	if sh.notices != nil {
		p.Created = sh.notices.Joined
	}
	return p
}

// build makes the request handler for a configuration.
// built is what build makes from a configuration: the public handler, and
// the modules' control panel routes and tabs.
type built struct {
	handler http.Handler
	admin   *http.ServeMux
	tabs    []admin.Tab
	// managed is the managed sign-in, when that's the identity mode.
	managed *api.Managed
	// playback serves playbacks; its janitor ends the idle ones.
	playback api.Playback
	// library is what the site's routes see titles through.
	library api.Library
	// apply makes what's shared follow this configuration (the email
	// server, the artwork prefetch, federation's discovery and address):
	// called once the build is taken, so a refused one changes nothing.
	apply func()
}

func build(cfg *config.Config, sh *shared) (*built, error) {
	logger, db, k := sh.logger, sh.db, sh.keys
	var ids *identity.Resolver
	switch cfg.Identity.Mode {
	case "oidc", "managed":
		ids = identity.NewHeaderless()
	default:
		return nil, fmt.Errorf("identity mode %q is not supported", cfg.Identity.Mode)
	}
	prov := newProvisioner(cfg, sh)

	sessions := &api.Sessions{Provisioner: prov, Store: db, Logger: logger, Lifetime: 30 * 24 * time.Hour}
	checker := &pin.Checker{Key: k.PIN, Store: db, MaxFailures: cfg.Limits.PINAttempts}
	identityMiddleware := ids.Middleware
	// Overfin's own sign-in, and step-up, when it has them.
	var signIn []routes.Set
	if o := cfg.OIDC; o.Enabled() {
		// Only in oidc mode: the others refuse [oidc].
		needGroups := cfg.Identity.RequiredGroup != ""
		groupsClaim := ""
		if needGroups || adminGroup(cfg) != "" {
			groupsClaim = o.GroupsClaim
		}
		auth := &api.Auth{Sessions: sessions, Store: db, Provisioner: prov, Logger: logger,
			FreshFor:      time.Duration(o.FreshForMinutes) * time.Minute,
			LoginLifetime: 30 * 24 * time.Hour,
			Recheck:       time.Duration(o.RecheckMinutes) * time.Minute,
			NeedGroups:    needGroups,
			AdminGroup:    adminGroup(cfg),
			Provider: &oidc.Provider{Issuer: o.Issuer, ClientID: o.ClientID, ClientSecret: cfg.Secrets.OIDCClientSecret,
				RedirectURL: o.RedirectURL, GroupsClaim: groupsClaim, HTTP: oidc.NewClient(o.Dial)}}
		sessions.StepUpURL, sessions.FreshFor = api.StepUpPath, auth.FreshFor
		signIn = append(signIn, auth)
		sessions.SignIn = auth
		// The login cookie sets the identity; the headerless resolver only
		// finds the client address.
		identityMiddleware = func(h http.Handler) http.Handler { return ids.Middleware(auth.Middleware(h)) }
	}
	var managed *api.Managed
	if cfg.Identity.Mode == "managed" {
		managed = &api.Managed{Sessions: sessions, Store: db, Provisioner: prov, CodeKey: k.EmailLink, DeviceKey: k.Device,
			Proof: sh.proof, Limits: sh.signIn, Mail: sh.mailer, Emails: sh.emails, SiteURL: siteURL(cfg),
			LoginLifetime: 30 * 24 * time.Hour, FreshFor: 5 * time.Minute, Logger: logger}
		if cfg.Site.Demo {
			managed.DemoEmail, managed.DemoPassword = cfg.Site.DemoEmail, cfg.Site.DemoPassword
		}
		sessions.StepUpURL, sessions.FreshFor, sessions.SignIn = api.StepUpPath, managed.FreshFor, managed
		signIn = append(signIn, managed)
		identityMiddleware = func(h http.Handler) http.Handler { return ids.Middleware(managed.Middleware(h)) }
	}
	var exec *delivery.Executor
	if sh.delivery != nil {
		// The operator's switch "players may get the original file", as
		// this configuration says.
		e := *sh.delivery
		original := cfg.Limits.OriginalFile != "off"
		e.OriginalFile = func() bool { return original }
		exec = &e
	}
	lib := api.Library{Delivery: exec, MaxBitrateKbps: cfg.Limits.MaxBitrateKbps, Sessions: sessions, Provisioner: prov, Images: sh.images, Previews: sh.previews, CursorKey: k.Cursor, CopyKey: k.CopyID,
		Titles: sh.titles, Texts: sh.texts, Searches: sh.searches, Lookups: sh.lookups, Logger: logger,
		Interests: func(ctx context.Context) ([]store.ProfileTitle, error) { return interests(ctx, sh) }}
	// The gateway's prefetch of new titles' artwork (backend only).
	prefetch := http.HandlerFunc(lib.PrefetchArtwork)
	// Discovery, with TMDB.
	var disc *api.Discovery
	if sh.source() != nil {
		disc = &api.Discovery{Library: lib, Store: db}
	}
	// In demo mode, the wishlist shows, its wishes going nowhere.
	sessions.Offers = api.Offers{Discovery: disc != nil, Wishes: cfg.Wishes.To != "" || cfg.Site.Demo}
	sessions.Demo = cfg.Site.Demo
	pb := api.Playback{Library: lib, Tickets: sh.tickets,
		MaxBitrateKbps:  cfg.Limits.MaxBitrateKbps,
		MaxTranscodes:   cfg.Limits.MaxTranscodesTotal,
		RefuseOverLimit: cfg.Limits.OnLimit == "refuse", PeerTranscodeReserve: cfg.Limits.PeerTranscodeReserve,
		Logger: logger}
	pb.Delivery = lib.Delivery
	// Federation: paired servers' viewers play too.
	pb.Engine = sh.fed.current
	// The modules, with their control panel routes and tabs.
	b := &built{admin: http.NewServeMux(), playback: pb, library: lib}
	var mounts []api.Mount
	for _, m := range modules {
		info := m.Info()
		mounts = append(mounts, api.Mount{Module: m, Library: lib, DB: sh.moduleDBs[info.Name], Logger: logger, Admin: b.admin,
			Settings: cfg.Modules[info.Name], SiteURL: siteURL(cfg), SignUps: signUps(cfg, sh.keys)})
		b.tabs = append(b.tabs, admin.Tab{Name: info.Name, Description: info.Description, UI: info.AdminUI})
	}
	for i := range mounts {
		mounts[i].Peers = mounts
	}
	offers, err := api.SetupOffers(mounts)
	if err != nil {
		return nil, err
	}
	sessions.SetupOffers = offers
	if managed != nil {
		managed.Mounts = mounts // newcomers' invitations
		b.managed = managed
	}
	sets := []routes.Set{
		api.Account{Sessions: sessions, Provisioner: prov, Logger: logger, Mounts: mounts,
			PINs: checker,
			// With Overfin's own sign-in, newcomers name their profile first.
			AskFirst: managed != nil, EndPlaybacks: pb.EndWhere},
		api.Profiles{Sessions: sessions, Provisioner: prov, Store: db,
			PINs: checker, LogoutURL: cfg.Identity.LogoutURL, Logger: logger,
			EndPlaybacks: pb.EndWhere},
		api.Branding{Store: db},
		api.Info{Store: db, Mounts: mounts},
		// Overfin's own pages (signing in, invitations), whatever the
		// sign-in.
		api.Pages{Proof: sh.proof},
		api.Invitations{Mounts: mounts, Managed: managed, Store: db, Logger: logger},
	}
	sets = append(sets, signIn...)
	// Federation: its routes answer paired servers only, and a server using
	// a live code; with neither, everything is a plain 404.
	// The engine running (its settings follow at apply), or the first
	// start's.
	eng := sh.fed.engine.Load()
	if eng == nil {
		eng = sh.federation(cfg)
	}
	if eng != nil {
		sets = append(sets, fedRoutes{engine: eng})
	}
	sets = append(sets, lib, pb, api.Stream{Playback: pb})
	if disc != nil {
		sets = append(sets, disc)
	}
	// Wishlists, when the operator chose where wishes go.
	if cfg.Wishes.To != "" || cfg.Site.Demo {
		sets = append(sets, api.Wishes{Library: lib})
	}
	// Modules go behind the same guards as the core's own routes.
	for _, m := range mounts {
		sets = append(sets, m)
	}
	siteHandler, err := newSite(cfg.Site, api.SiteGate(sessions.SignIn, prov))
	if err != nil {
		return nil, err
	}
	if edgeSigner != nil {
		// The backend: signed-in visitors get the gateway's first check.
		inner := identityMiddleware
		identityMiddleware = func(h http.Handler) http.Handler { return inner(issueEdge(h)) }
	}
	h, err := server.New(logger, identityMiddleware, siteHandler, sets...)
	if err != nil {
		return nil, err
	}
	b.handler = discoveryFirst(&sh.fed, cfg.Federation.Discovery, h)
	b.apply = func() {
		if cfg.Mail.Enabled() {
			sh.mail.Store(senderFor(cfg.Mail, cfg.Secrets.MailPassword, sh.db))
			sh.mailInFile = true
		}
		prefetchArtwork.Store(&prefetch)
		sh.federation(cfg)
	}
	return b, nil
}

// newSite is the website Overfin serves beside the API: the one this build
// includes, the operator's own client from a folder, or none (nil).
func newSite(s config.Site, gate site.Gate) (http.Handler, error) {
	switch s.Serve {
	case "none":
		return nil, nil
	case "builtin":
		if builtinSite == nil {
			return nil, nil // this build includes none
		}
		// A build's client is a single-page app with real paths
		// (/item/…): every page is its index.html.
		return site.Embedded(builtinSite, s.CSP, true, gate)
	default:
		if files.Holds(s.Serve) {
			return nil, fmt.Errorf("site.serve: %q is, holds or lies in one of Overfin's own folders (its database, key, cache, temporary files or settings)", s.Serve)
		}
		return site.Folder(s.Serve, s.CSP, s.SPAFallback, gate)
	}
}

// siteURL is the site's public address, wherever a link to it is made
// (emails, invitations, sign-in links): site.url, else the domain its
// gateway gets a certificate for, else the identity provider's return address;
// empty when none says.
func siteURL(cfg *config.Config) string {
	if cfg.Site.URL != "" {
		return strings.TrimSuffix(cfg.Site.URL, "/")
	}
	if cfg.HTTPS.Enabled() {
		return "https://" + cfg.HTTPS.Domain
	}
	u, err := url.Parse(cfg.OIDC.RedirectURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return "https://" + u.Host
}

// effective completes a configuration read from the file with the feature
// settings, which live in the database. On the first start they come from
// the file's feature sections, or the defaults, and are saved; after that
// the database holds them, and the file's are ignored.
func effective(ctx context.Context, cfg *config.Config, db *store.Store, logger *slog.Logger) (*config.Config, error) {
	raw, stored, err := db.Features(ctx)
	if err != nil {
		return nil, err
	}
	f := cfg.Features()
	if stored {
		f = config.DefaultFeatures()
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("feature settings in the database: %w", err)
		}
		if cfg.FeaturesInFile {
			logger.Warn("the configuration file's feature settings are ignored: the control panel holds them; " +
				"remove [limits], [wishes] and [modules] from the file")
		}
	} else {
		if raw, err = json.Marshal(f); err != nil {
			return nil, err
		}
		if err := db.SetFeatures(ctx, raw); err != nil {
			return nil, err
		}
		if cfg.FeaturesInFile {
			logger.Info("feature settings imported from the configuration file into the database; " +
				"the control panel holds them from now on, so their sections can be removed from the file")
		}
	}
	return cfg.WithFeatures(f)
}

// gateway serves every request with the handler built from the current
// configuration, and swaps it when the configuration is reloaded. Requests
// already running finish on the handler they started with.
type gateway struct {
	path string
	sh   *shared

	mu      sync.Mutex // one reload at a time
	mailMu  sync.Mutex // one email change at a time
	gpuMu   sync.Mutex // one transcoding test or change at a time
	gpuTest atomic.Pointer[admin.GPUTest]
	cfg     *config.Config
	current atomic.Pointer[built]
	// stopPocketID stops the start's setting up of Pocket ID, if it's
	// still trying, once a reload gave Pocket ID newer values (under mu).
	stopPocketID context.CancelFunc
}

func newGateway(path string, cfg *config.Config, sh *shared) (*gateway, error) {
	if sh.signIn == nil {
		sh.signIn = api.NewSignInLimits()
	}
	if sh.accounts == nil {
		sh.accounts = &provision.Shared{}
	}
	cfg, err := effective(context.Background(), cfg, sh.db, sh.logger)
	if err != nil {
		return nil, err
	}
	b, err := build(cfg, sh)
	if err != nil {
		return nil, err
	}
	g := &gateway{path: path, sh: sh, cfg: cfg}
	b.apply()
	g.current.Store(b)
	return g, nil
}

// forgetTMDB deletes TMDB's data, its kept images too: Overfin no longer
// gets any.
func (g *gateway) forgetTMDB(ctx context.Context) error {
	if err := g.sh.db.ForgetTMDB(ctx); err != nil {
		return err
	}
	return g.sh.images.ForgetKept()
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.current.Load().handler.ServeHTTP(w, r)
}

// CanMail says whether Overfin's own sign-in can send emails with links:
// invitations by email, confirming addresses, forgotten passwords.
func (g *gateway) CanMail() bool {
	m := g.current.Load().managed
	return m != nil && m.CanMail()
}

// site is the site's address, without a final slash; "" when unknown. It
// reads the configuration under g.mu: a reload or a features change
// replaces it.
func (g *gateway) site() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.TrimSuffix(siteURL(g.cfg), "/")
}

// SendInvitation emails an invitation's link, in the default language.
func (g *gateway) SendInvitation(ctx context.Context, to, link string) error {
	// Said to the panel as admin.Problem, which it shows as is.
	s := g.sh.mail.Load()
	if s == nil {
		return admin.Problem("Email is off: set it up first.")
	}
	// Only this site's invitations go out from its address.
	if site := g.site(); site == "" || !strings.HasPrefix(link, site+"/invite/") {
		return admin.Problem("That isn't one of this site's invitation links.")
	}
	_, lang, _, _ := g.sh.db.Languages(ctx)
	msg, err := g.sh.emails.Write(ctx, "invite", lang, emails.Vars{Link: link})
	if err != nil {
		return err
	}
	if err := s.SendMessage(ctx, to, msg); err != nil {
		return admin.Problem("It didn't go through: " + mail.Reason(err))
	}
	return nil
}

// CanSendMail says whether emails can be sent: the SMTP server is set.
func (g *gateway) CanSendMail() bool { return g.sh.mail.Load() != nil }

// SendPairingCode emails a federation pairing code to another server's
// operator, in the default language.
func (g *gateway) SendPairingCode(ctx context.Context, to, code, group string, expires time.Time) error {
	s := g.sh.mail.Load()
	if s == nil {
		return admin.Problem("Email is off: set it up first.")
	}
	// Only pairing codes go out this way.
	if !strings.HasPrefix(code, "msfp-pair-0.") || len(code) > 1200 {
		return admin.Problem("That isn't a pairing code.")
	}
	_, lang, _, _ := g.sh.db.Languages(ctx)
	msg, err := g.sh.emails.Write(ctx, "code", lang, emails.Vars{Code: code, Group: group, Date: expires})
	if err != nil {
		return err
	}
	if err := s.SendMessage(ctx, to, msg); err != nil {
		return admin.Problem("It didn't go through: " + mail.Reason(err))
	}
	return nil
}

// ReleaseInvitation gives back the use of an invitation held for someone
// who registered, as the control panel removes them.
func (g *gateway) ReleaseInvitation(ctx context.Context, code string) error {
	if m := g.current.Load().managed; m != nil {
		return m.ReleaseInvitation(ctx, code)
	}
	return nil
}

// SetupLink makes someone a new setup link (managed sign-in only).
func (g *gateway) SetupLink(ctx context.Context, subject string, send bool) (string, time.Time, error) {
	m := g.current.Load().managed
	if m == nil {
		return "", time.Time{}, problem("Overfin's own sign-in is off.")
	}
	return m.SetupLink(ctx, subject, send)
}

// AdminRoutes serves the modules' control panel routes.
func (g *gateway) AdminRoutes() http.Handler { return g.current.Load().admin }

// Tabs lists the modules, for the control panel.
// Interests lists what profiles keep for later in the modules (the
// watchlist), by title key, for the title valuation.
func (g *gateway) Interests(ctx context.Context) ([]store.ProfileTitle, error) {
	return interests(ctx, g.sh)
}

// VisibleWishes keeps the wishes their profiles may see now, as the
// configuration in effect has it (api.Library.VisibleWishes).
func (g *gateway) VisibleWishes(ctx context.Context, wishes []store.Wish) ([]store.Wish, error) {
	return g.current.Load().library.VisibleWishes(ctx, wishes)
}

// interests is gateway.Interests.
func interests(ctx context.Context, sh *shared) ([]store.ProfileTitle, error) {
	var out []store.ProfileTitle
	for _, m := range modules {
		mi, ok := m.(feature.Interested)
		if !ok {
			continue
		}
		list, err := mi.Interests(ctx, sh.moduleDBs[m.Info().Name])
		if err != nil {
			return nil, err
		}
		for _, i := range list {
			rest, ok := strings.CutPrefix(i.TitleID, library.TitlePrefix)
			if !ok {
				continue
			}
			if r, ok := store.ParseTitleKey(strings.ReplaceAll(rest, "_", "/")); ok && r.Kind != "item" {
				out = append(out, store.ProfileTitle{ProfileID: i.ProfileID, Title: r.Key()})
			}
		}
	}
	return out, nil
}

func (g *gateway) Tabs() []admin.Tab {
	return g.current.Load().tabs
}

// pocketIDChanged says whether Pocket ID must be given Overfin's client and
// groups again for cfg: what it was given (setUpPocketID) changed.
func pocketIDChanged(old, cfg *config.Config) bool {
	return cfg.Connector.Kind == "pocketid" && cfg.OIDC.Enabled() && (old.OIDC.ClientID != cfg.OIDC.ClientID ||
		old.Secrets.OIDCClientSecret != cfg.Secrets.OIDCClientSecret || old.OIDC.RedirectURL != cfg.OIDC.RedirectURL ||
		old.Identity.RequiredGroup != cfg.Identity.RequiredGroup)
}

// pocketIDAgain gives Pocket ID Overfin's client and groups at a reload;
// tests change it.
var pocketIDAgain = func(ctx context.Context, cfg *config.Config) error {
	p, client, groups := pocketIDSetup(cfg)
	return p.Setup(ctx, client, groups)
}

// pocketIDTimeout bounds setting Pocket ID up again at a reload.
const pocketIDTimeout = 30 * time.Second

// reload reads the configuration again and, if it's valid and needs no
// restart, switches to it. Otherwise nothing changes and the error says why.
// A change Pocket ID must know of is given to it first: Pocket ID refusing
// it refuses the reload.
func (g *gateway) reload(getenv func(string) string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	cfg, err := config.Load(g.path, getenv)
	if err != nil {
		return err
	}
	if cfg, err = effective(context.Background(), cfg, g.sh.db, g.sh.logger); err != nil {
		return err
	}
	if changed := restartOnly(g.cfg, cfg); len(changed) > 0 {
		return fmt.Errorf("these settings only change with a restart: %s", strings.Join(changed, ", "))
	}
	b, err := build(cfg, g.sh)
	if err != nil {
		return err
	}
	if pocketIDChanged(g.cfg, cfg) {
		// Under the lock, as all of a reload: a rare change, made by hand.
		ctx, cancel := context.WithTimeout(context.Background(), pocketIDTimeout)
		defer cancel()
		if err := pocketIDAgain(ctx, cfg); err != nil {
			return fmt.Errorf("the new client or groups couldn't be given to Pocket ID: %w", err)
		}
		if g.stopPocketID != nil {
			g.stopPocketID()
		}
		g.sh.logger.Info("Pocket ID is set up for Overfin again", "client", cfg.OIDC.ClientID)
	}
	b.apply()
	g.current.Store(b)
	g.cfg = cfg
	return nil
}

// Provisioner is the provisioner of the configuration in effect.
func (g *gateway) Provisioner() *provision.Provisioner {
	g.mu.Lock()
	defer g.mu.Unlock()
	return newProvisioner(g.cfg, g.sh)
}

// Transcoding is the GPU family chosen, and its device.
func (g *gateway) Transcoding(ctx context.Context) (family, device string, err error) {
	return g.sh.db.Transcoding(ctx)
}

// TestTranscoding starts testing a GPU family on a few videos of the
// index, in the background: TranscodingTest says how it goes. Each has
// its first seconds converted by Overfin's ffmpeg, as a play would be,
// on that GPU.
func (g *gateway) TestTranscoding(ctx context.Context, family, device string) error {
	f, ok := gpu.Find(family)
	if !ok {
		return admin.Problem("Overfin doesn't know that GPU.")
	}
	if !f.Converts() {
		return admin.Problem("Overfin converts video on NVIDIA, Intel and AMD GPUs and on the processor for now: this GPU makes seek-bar previews only.")
	}
	if g.sh.maker == nil {
		return admin.Problem("Overfin converts no video here: its image's ffmpeg isn't there.")
	}
	if !g.gpuMu.TryLock() {
		return admin.Problem("A test is running already.")
	}
	state := admin.GPUTest{Family: f.ID, Device: device, Running: true}
	g.gpuTest.Store(&state)
	go func() {
		defer g.gpuMu.Unlock()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		final := g.testGPU(ctx, f, func(next admin.GPUTest) { g.gpuTest.Store(&next) })
		final.Running = false
		g.gpuTest.Store(&final)
	}()
	return nil
}

// testGPU converts the first seconds of the index's test copies on
// family f, saying each result as it comes.
func (g *gateway) testGPU(ctx context.Context, f gpu.Family, progress func(admin.GPUTest)) admin.GPUTest {
	state := *g.gpuTest.Load()
	copies, err := g.sh.db.TestCopies(ctx)
	switch {
	case err != nil:
		g.sh.logger.Error("testing a GPU failed", "err", err)
		state.Error = "The test failed; Overfin's log says why."
		return state
	case len(copies) == 0:
		state.Error = "There's nothing to test with yet: add a library with films or series first."
		return state
	}
	state.Total = len(copies)
	progress(state)
	hw := hardwareOf(f, state.Device)
	for _, c := range copies {
		r := gpu.Result{Kind: gpu.Kind(c.Facts.Video)}
		name, took, reason, err := g.sh.maker.Try(ctx, c, hw)
		r.Title = name
		switch {
		case err != nil:
			r.Reason = "Overfin can't read this video now."
			g.sh.logger.Warn("a GPU test couldn't read a video", "err", err)
		case reason != "":
			r.Reason = reason
		default:
			r.OK = true
			if took > 0 {
				r.Speed = gpu.Round(delivery.TestSeconds / took.Seconds())
			}
		}
		state.Results = append(slices.Clone(state.Results), r)
		progress(state)
	}
	return state
}

// TranscodingTest is how the last test went, or goes; nil before any.
func (g *gateway) TranscodingTest() *admin.GPUTest { return g.gpuTest.Load() }

// SetTranscoding saves the GPU family chosen: plays started from now on
// use it.
func (g *gateway) SetTranscoding(ctx context.Context, family, device string) error {
	f, ok := gpu.Find(family)
	if !ok {
		return admin.Problem("Overfin doesn't know that GPU.")
	}
	if !g.gpuMu.TryLock() {
		return admin.Problem("A test is running: wait for it.")
	}
	defer g.gpuMu.Unlock()
	return g.sh.db.SetTranscoding(ctx, f.ID, device)
}

// NowPlaying lists the live playbacks for the control panel.
func (g *gateway) NowPlaying() ([]playback.Live, int) {
	pb := g.current.Load().playback
	return pb.Tickets.Live(time.Now()), pb.MaxTranscodes
}

// EndPlayback stops a playback from the control panel.
func (g *gateway) EndPlayback(id string) bool { return g.current.Load().playback.EndByAdmin(id) }

// EndPlaybacksOf stops an account's playbacks, or one session's.
func (g *gateway) EndPlaybacksOf(accountID, sessionID string) {
	g.current.Load().playback.EndOf(accountID, sessionID)
}

// Previews is whether Overfin makes seek-bar previews.
func (g *gateway) Previews(ctx context.Context) (bool, error) { return g.sh.db.Previews(ctx) }

// SetPreviews saves whether Overfin makes seek-bar previews; switched on,
// they start now.
func (g *gateway) SetPreviews(ctx context.Context, on bool) error {
	if err := g.sh.db.SetPreviews(ctx, on); err != nil {
		return err
	}
	if g.sh.previews != nil {
		g.sh.previews.Wake()
	}
	return nil
}

// Marks is whether Overfin marks intros, recaps and end credits itself.
func (g *gateway) Marks(ctx context.Context) (bool, error) { return g.sh.db.Marks(ctx) }

// SetMarks saves whether Overfin marks intros, recaps and end credits;
// switched on, marking starts now.
func (g *gateway) SetMarks(ctx context.Context, on bool) error {
	if err := g.sh.db.SetMarks(ctx, on); err != nil {
		return err
	}
	if on && g.sh.marks != nil {
		g.sh.marks.Wake()
	}
	return nil
}

// FederationUncallable says whether this server's operator said it can't
// be called (MSFP core section 7.5).
func (g *gateway) FederationUncallable(ctx context.Context) (bool, error) {
	if eng := g.sh.fed.current(); eng != nil {
		sv, err := eng.Server(ctx)
		return sv.Uncallable, err
	}
	return uncallableRecord(ctx, g.sh.db)
}

// SetFederationUncallable says whether this server can't be called: it
// federates under its address of the form https://msfp-<26
// characters>.invalid, or its site's again (the engine's SetUncallable).
// Paired servers are told by the move of address.
func (g *gateway) SetFederationUncallable(ctx context.Context, on bool) error {
	eng := g.sh.fed.current()
	if eng == nil {
		return errors.New("federation needs the site's https address first")
	}
	return eng.SetUncallable(ctx, on)
}

// source is where TMDB's data comes from: TMDB itself, with the operator's
// token; nil without one.
func (sh *shared) source() tmdb.Source {
	if sh.tmdb != nil {
		return sh.tmdb
	}
	return nil
}

// tmdbSource is the current source of TMDB's data, for the keepers.
func (g *gateway) tmdbSource() tmdb.Source {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sh.source()
}

// titleSource is where the library's titles are described: TMDB itself.
// textSource is TMDB answering in a language, for titles' texts; nil when
// TMDB isn't reachable.
func (g *gateway) textSource(language string) catalog.TitleSource {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sh.tmdb == nil {
		return nil
	}
	c := *g.sh.tmdb
	c.Language = func() string { return language }
	return &c
}

// logoSource is TMDB answering in a language, for titles' logos; nil when
// TMDB isn't reachable.
func (g *gateway) logoSource(language string) catalog.LogoSource {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sh.tmdb == nil {
		return nil
	}
	c := *g.sh.tmdb
	c.Language = func() string { return language }
	return &c
}

func (g *gateway) titleSource() catalog.TitleSource {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sh.tmdb != nil {
		return g.sh.tmdb
	}
	return nil
}

// episodeIMDbSource is TMDB, for episodes' IMDb IDs; nil without it.
func (g *gateway) episodeIMDbSource() catalog.EpisodeIMDbSource {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sh.tmdb != nil {
		return g.sh.tmdb
	}
	return nil
}

// collectionSource is TMDB, for collections; nil without it.
func (g *gateway) collectionSource() catalog.CollectionSource {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sh.tmdb != nil {
		return g.sh.tmdb
	}
	return nil
}

// pickSource is where the picks' lists come from: TMDB itself; nil
// without it.
func (g *gateway) pickSource() catalog.PickSource {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sh.tmdb != nil {
		return g.sh.tmdb
	}
	return nil
}

// ratingSource is where certifications come from.
func (g *gateway) ratingSource() ratings.Source {
	if src := g.tmdbSource(); src != nil {
		return ratings.TMDB{Source: src}
	}
	return nil
}

// TMDBToken says whether TMDB has the operator's key, and whether the
// environment gives it (then only the environment changes it).
func (g *gateway) TMDBToken() (set, inEnv bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sh.tmdb != nil, g.cfg.Secrets.TMDBToken != ""
}

// SetTMDBToken tests and saves the operator's TMDB token, and uses it at once;
// "" removes it, and TMDB's data with it, as TMDB's terms ask. Errors say what's wrong in plain words.
func (g *gateway) SetTMDBToken(ctx context.Context, token string) (string, error) {
	inEnv := func() error {
		if g.cfg.Secrets.TMDBToken != "" {
			return admin.Problem("TMDB's token is set in Overfin's environment (OVERFIN_TMDB_TOKEN): change it there.")
		}
		return nil
	}
	g.mu.Lock()
	err := inEnv()
	g.mu.Unlock()
	if err != nil {
		return "", err
	}
	// Asked of TMDB without the lock: that can take seconds, and keepers
	// and the panel wait for the lock meanwhile.
	token = strings.TrimSpace(token)
	var client *tmdb.Client
	if token != "" {
		c, err := checkTMDBToken(ctx, g.sh.db, token)
		if err != nil {
			return "", forPage(err)
		}
		client = c
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// Again: a reload may have brought the environment's meanwhile.
	if err := inEnv(); err != nil {
		return "", err
	}
	old := g.sh.tmdb
	g.sh.tmdb = client
	b, err := build(g.cfg, g.sh)
	// Removing it: TMDB's data goes first, so a failure there leaves the
	// token in use and kept (and the panel's Remove, to try again); the
	// keepers asking TMDB wait for the lock held here, and the artwork
	// fetched before keeps nothing after (images.ForgetKept).
	if err == nil && client == nil {
		if err = g.forgetTMDB(ctx); err != nil {
			g.sh.tmdb = old
			g.sh.logger.Error("TMDB's data couldn't all be removed, so its token stays", "err", err)
			return "", admin.Problem("Not all of TMDB's data kept so far could be removed, so the token stays: try again (the log says why).")
		}
	}
	if err == nil {
		err = g.sh.db.SetTMDBToken(ctx, token)
	}
	if err != nil {
		g.sh.tmdb = old
		return "", err
	}
	b.apply()
	g.current.Store(b)
	if g.sh.titles != nil {
		g.sh.titles.Wake()
	}
	if g.sh.lists != nil {
		g.sh.lists.Wake()
	}
	if g.sh.ratings != nil {
		g.sh.ratings.Wake()
	}
	if client == nil {
		g.sh.logger.Info("TMDB's token removed in the control panel")
		return "No TMDB token: titles have no names or pictures, discovery is off and kids profiles see nothing.", nil
	}
	g.sh.logger.Info("TMDB's token set in the control panel")
	return "TMDB takes the token: titles, artwork and ratings come now.", nil
}

// Features returns the feature settings in effect.
func (g *gateway) Features() config.Features {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.Features()
}

// SetFeatures validates new feature settings, saves them and switches to
// them at once. Invalid ones change nothing; the error says why.
func (g *gateway) SetFeatures(ctx context.Context, f config.Features) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	cfg, err := g.cfg.WithFeatures(f)
	if err != nil {
		return err
	}
	b, err := build(cfg, g.sh)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(cfg.Features())
	if err != nil {
		return err
	}
	if err := g.sh.db.SetFeatures(ctx, raw); err != nil {
		return err
	}
	b.apply()
	g.current.Store(b)
	g.cfg = cfg
	return nil
}

// restartOnly lists the settings that differ between old and new but can't
// change while running: the address Overfin listens on, its database, and
// the key its data is sealed with.
func restartOnly(old, new *config.Config) []string {
	var changed []string
	if old.Storage.Path != new.Storage.Path {
		changed = append(changed, "storage.path")
	}
	if old.Admin != new.Admin {
		changed = append(changed, "admin")
	}
	// The site's address, from oidc.redirect_url too when neither says.
	if old.HTTPS != new.HTTPS || old.Site.URL != new.Site.URL || siteURL(old) != siteURL(new) {
		changed = append(changed, "https, site.url")
	}
	if old.Site.Demo != new.Site.Demo || old.Site.DemoEmail != new.Site.DemoEmail || old.Site.DemoPassword != new.Site.DemoPassword {
		changed = append(changed, "site.demo, site.demo_email, site.demo_password")
	}
	if old.Connector != new.Connector || old.Secrets.ConnectorToken != new.Secrets.ConnectorToken {
		changed = append(changed, "connector")
	}
	if !bytes.Equal(old.Secrets.Key, new.Secrets.Key) {
		changed = append(changed, "OVERFIN_SECRET_KEY")
	}
	// Federation's, read once when it starts (its engine, the outbound
	// dialer's loopback rule, plain http for tests).
	if !slices.Equal(old.Site.Certificates, new.Site.Certificates) {
		changed = append(changed, "site.certificates")
	}
	if old.Federation.AllowLoopback != new.Federation.AllowLoopback {
		changed = append(changed, "federation.allow_loopback")
	}
	if old.Federation.TestPlainHTTP != new.Federation.TestPlainHTTP {
		changed = append(changed, "federation.test_plain_http")
	}
	if old.Federation.BurnIn != new.Federation.BurnIn {
		changed = append(changed, "federation.burn_in")
	}
	// Read once at start: the panel's People and Email, the notices, the
	// first admin's setup.
	if old.Identity.Mode != new.Identity.Mode {
		changed = append(changed, "identity.mode")
	}
	// TMDB's client, made once from it; the panel's token is changed there.
	if old.Secrets.TMDBToken != new.Secrets.TMDBToken {
		changed = append(changed, "OVERFIN_TMDB_TOKEN")
	}
	// The file's email taken over from the panel's, or given back: the
	// panel's is read at start. A change within [mail] applies at once.
	if old.Mail.Enabled() != new.Mail.Enabled() {
		changed = append(changed, "[mail] added or removed")
	}
	return changed
}

// signUps makes invitations' sign-up links at Pocket ID, whose accounts
// join the group the site requires; nil with other providers.
func signUps(cfg *config.Config, k *keys.Keys) api.SignUps {
	cn := cfg.Connector
	if cn.Kind != "pocketid" || !cfg.OIDC.Enabled() {
		return nil
	}
	box, err := seal.New(k.TokenEncryption)
	if err != nil {
		return nil
	}
	p := &connector.PocketID{BaseURL: cn.URL, Key: cfg.Secrets.ConnectorToken, HTTP: oidc.NewClient(cn.Dial)}
	var groups []string
	if g := cfg.Identity.RequiredGroup; g != "" {
		groups = append(groups, g)
	}
	return &pocketSignUps{p: p, box: box, groups: groups, issuer: strings.TrimSuffix(cfg.OIDC.Issuer, "/")}
}

// pocketSignUps are invitations' sign-up tokens at Pocket ID. Pocket ID 3
// keeps only a token's hash, so the link's ID given to the invitation
// holds the token itself, sealed with this server's key, and the sign-ups
// the invitation allows after this token's ("any" for no limit): "s2.
// <left>.<its ID>.<the token, sealed>". Pocket ID takes 100 uses a token
// at most: one spent with sign-ups left is followed by a new one, so the
// uses are counted across tokens and the invitation's limit is kept.
// "s1.<its ID>.<sealed>" is from before the count (its token had all the
// uses an invitation with a limit gave), and a bare ID from before that,
// its token read back from Pocket ID, as Pocket ID 2 lists them.
type pocketSignUps struct {
	p      *connector.PocketID
	box    *seal.Box
	groups []string
	issuer string
}

// pocketUses is the most uses Pocket ID gives a sign-up token.
const pocketUses = 100

// anyLeft is no limit on sign-ups, in a link's ID.
const anyLeft = -1

// signUpContext binds a sealed token to its ID.
func signUpContext(id string) string { return "pocket id sign-up token " + id }

// keyed is the link's ID for a token, with the sign-ups left after it.
func (s *pocketSignUps) keyed(t connector.SignupToken, left int) string {
	n := "any"
	if left != anyLeft {
		n = strconv.Itoa(left)
	}
	return "s2." + n + "." + t.ID + "." + base64.RawURLEncoding.EncodeToString(s.box.Seal([]byte(t.Token), signUpContext(t.ID)))
}

// unkeyed is a link's ID's token ID, token ("" when it doesn't hold it),
// and the sign-ups left after it (known false for an ID from before the
// count).
func (s *pocketSignUps) unkeyed(key string) (id, token string, left int, known bool) {
	rest, ok := strings.CutPrefix(key, "s2.")
	if ok {
		var n string
		n, rest, _ = strings.Cut(rest, ".")
		if n == "any" {
			left, known = anyLeft, true
		} else if v, err := strconv.Atoi(n); err == nil && v >= 0 {
			left, known = v, true
		}
	} else if rest, ok = strings.CutPrefix(key, "s1."); !ok {
		return key, "", 0, false
	}
	id, sealed, _ := strings.Cut(rest, ".")
	b, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		return id, "", left, known
	}
	plain, err := s.box.Open(b, signUpContext(id))
	if err != nil {
		return id, "", left, known
	}
	return id, string(plain), left, known
}

// link is where people use a token: Pocket ID's issuer is its public
// address.
func (s *pocketSignUps) link(token string) string { return s.issuer + "/st/" + url.PathEscape(token) }

// Link gives the previous token's link while it works; once spent, a new
// token's for the sign-ups left (none left: no link), and once expired, a
// new token's for the invitation's uses left (0: no limit). One whose
// token can't be told any more is deleted for the new one.
func (s *pocketSignUps) Link(ctx context.Context, previous string, uses int, until time.Time) (string, string, error) {
	if uses == 0 {
		uses = anyLeft
	}
	if previous != "" {
		id, token, left, known := s.unkeyed(previous)
		if !known {
			// From before the count: its token had all of a limited
			// invitation's uses.
			left = 0
			if uses == anyLeft {
				left = anyLeft
			}
		}
		t, err := s.p.FindSignupToken(ctx, id)
		switch {
		case err == nil && t.UsedUp && left == 0:
			return "", previous, nil
		case err == nil && t.UsedUp:
			// Spent, with sign-ups left: deleted (the invitation's
			// deletion drops only its current token), and a new token for
			// those, within what Overfin still allows.
			if err := s.p.DeleteSignupToken(ctx, id); err != nil {
				return "", "", err
			}
			if uses != anyLeft && (left == anyLeft || uses < left) {
				left = uses
			}
			return s.newToken(ctx, left, until)
		case err == nil && token != "":
			return s.link(token), previous, nil
		case err == nil && t.Token != "":
			// An ID from before, Pocket ID 2 listing its token: kept now.
			return s.link(t.Token), s.keyed(t, left), nil
		case err == nil:
			if err := s.p.DeleteSignupToken(ctx, id); err != nil {
				return "", "", err
			}
		case !errors.Is(err, connector.ErrNotFound):
			return "", "", err
		}
	}
	return s.newToken(ctx, uses, until)
}

// newToken makes a token for uses sign-ups (anyLeft: no limit), 100 at
// most, its link's ID carrying the rest.
func (s *pocketSignUps) newToken(ctx context.Context, uses int, until time.Time) (string, string, error) {
	take, left := pocketUses, anyLeft
	if uses != anyLeft {
		take = min(uses, pocketUses)
		left = uses - take
	}
	t, err := s.p.NewSignupToken(ctx, take, time.Until(until), s.groups)
	if err != nil {
		return "", "", err
	}
	return s.link(t.Token), s.keyed(t, left), nil
}

// Drop deletes a token: its invitation was deleted or used up.
func (s *pocketSignUps) Drop(ctx context.Context, key string) error {
	id, _, _, _ := s.unkeyed(key)
	if id == "" {
		return nil
	}
	return s.p.DeleteSignupToken(ctx, id)
}

// Mail is the SMTP server's settings in effect, whether it has a password,
// and whether the configuration file sets them (then only the file changes
// them).
func (g *gateway) Mail() (m config.Mail, hasPassword, inFile bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.sh.mail.Load()
	if s == nil {
		return config.Mail{}, false, g.sh.mailInFile
	}
	return config.Mail{Host: s.Host, Port: s.Port, TLS: s.TLS, From: s.From, Username: s.Username},
		s.Password != "", g.sh.mailInFile
}

// SetMail changes the SMTP server, after a test email to testTo went
// through; an empty host turns emails off. An empty password keeps the
// current one, for the same server and username. Errors say what's wrong in
// plain words.
// MailTemplates lists Overfin's emails, with whose templates write them
// in the default language.
func (g *gateway) MailTemplates() ([]admin.MailTemplate, string) {
	_, lang, _, _ := g.sh.db.Languages(context.Background())
	var out []admin.MailTemplate
	for _, name := range emails.Names {
		out = append(out, admin.MailTemplate{Name: name,
			HTML: g.sh.emails.Origin(name, ".html", lang), Text: g.sh.emails.Origin(name, ".txt", lang)})
	}
	return out, g.sh.emails.Dir
}

// SendSample sends one of Overfin's emails to an address, in the default
// language, with a made-up code.
func (g *gateway) SendSample(ctx context.Context, name, to string) error {
	if !slices.Contains(emails.Names, name) {
		return admin.Problem("There's no such email.")
	}
	s := g.sh.mail.Load()
	if s == nil {
		return admin.Problem("Email is off: set it up first.")
	}
	_, lang, _, _ := g.sh.db.Languages(ctx)
	// A link that leads where the real one would, but works for nobody.
	site := g.site()
	v := emails.Vars{Link: map[string]string{
		"verify": site + "/signin#verify=sample", "reset": site + "/reset#reset=sample", "setup": site + "/setup#setup=sample",
		"exists": site + "/signin", "invite": site + "/invite/sample", "ending": site + "/",
	}[name], Name: "Alex", Date: time.Now().AddDate(0, 0, 7)}
	if name == "joined" {
		v.Name, v.Invitation = "alex@example.org", "Alex" // as an invitation's account
	}
	if name == "code" {
		v.Code, v.Group = "msfp-pair-0.sample", "Friends" // a code that works nowhere
	}
	msg, err := g.sh.emails.Write(ctx, name, lang, v)
	if err != nil {
		return err
	}
	if err := s.SendMessage(ctx, to, msg); err != nil {
		return admin.Problem("It didn't go through: " + mail.Reason(err))
	}
	return nil
}

func (g *gateway) SetMail(ctx context.Context, m config.Mail, password, testTo string) (string, error) {
	// One change at a time, apart from the gateway's lock: a test email
	// can take a while.
	g.mailMu.Lock()
	defer g.mailMu.Unlock()
	g.mu.Lock()
	inFile := g.sh.mailInFile
	g.mu.Unlock()
	if inFile {
		return "", admin.Problem("Email is set in Overfin's configuration file: change it there.")
	}
	m.Host, m.From, m.Username = strings.TrimSpace(m.Host), strings.TrimSpace(m.From), strings.TrimSpace(m.Username)
	if m.Host == "" {
		if err := g.sh.db.ForgetMail(ctx); err != nil {
			return "", err
		}
		g.sh.mail.Store(nil)
		g.sh.logger.Info("email turned off in the control panel")
		return "Email is off: people sign in with a password, or a sign-in link you hand them.", nil
	}
	m.Defaults()
	if err := m.Check(); err != nil {
		return "", problem(strings.ReplaceAll(err.Error(), "mail.", ""))
	}
	if old := g.sh.mail.Load(); password == "" && old != nil && old.Host == m.Host && old.Username == m.Username {
		password = old.Password
	}
	if m.Username != "" && password == "" {
		return "", admin.Problem("With a username, the SMTP server's password is needed too.")
	}
	s := senderFor(m, password, g.sh.db)
	_, lang, _, _ := g.sh.db.Languages(ctx)
	msg, err := g.sh.emails.Write(ctx, "test", lang, emails.Vars{})
	if err != nil {
		return "", err
	}
	if err := s.SendMessage(ctx, testTo, msg); err != nil {
		return "", admin.Problem("A test email to " + testTo + " didn't go through, so nothing changed: " + mail.Reason(err))
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	if err := g.sh.db.SetMail(ctx, raw, password); err != nil {
		return "", err
	}
	g.sh.mail.Store(s)
	g.sh.logger.Info("email set up in the control panel", "smtp", m.Host)
	return "Saved: a test email went to " + testTo + ".", nil
}

// adminGroup is the control panel's group, when people log in to the site
// with Overfin's own login: the site learns who's in it from their login.
// With managed sign-in, admins are marked as such, in a group of its own.
func adminGroup(cfg *config.Config) string {
	if cfg.Identity.Mode == "managed" {
		return api.ManagedAdminGroup
	}
	if cfg.Identity.Mode != "oidc" {
		return ""
	}
	return cfg.Admin.Group
}
