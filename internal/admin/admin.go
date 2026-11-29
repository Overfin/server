// Package admin is Overfin's control panel: a built-in web page and the API
// behind it, served on their own listener (SECURITY.md rule 81).
//
// Nothing here is reachable from the public API: the panel has its own
// listener, its own routes and its own sign-in. It answers only private
// addresses, refuses requests relayed for public ones, and lets in only
// members of the admin group, after a fresh login. A session ends after
// half an hour without activity, and after twelve hours at most.
package admin

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"html"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/msfp-io/msfp-go"
	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/connector"
	"github.com/overfin/server/internal/cookie"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/imdb"
	"github.com/overfin/server/internal/introskipper"
	"github.com/overfin/server/internal/lang"
	"github.com/overfin/server/internal/notices"
	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/provision"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/theme"
	"github.com/overfin/server/internal/tmdb"
)

// uiFiles are the control panel and the setup page, built from frontend/
// (npm run build there).
//
//go:embed all:dist
var uiFiles embed.FS

// Features is where the panel reads and changes the feature settings.
type Features interface {
	Features() config.Features
	SetFeatures(ctx context.Context, f config.Features) error
}

// TMDBTokens is where the panel reads and changes the operator's TMDB token.
type TMDBTokens interface {
	// TMDBToken says whether there's one, and whether the environment sets
	// it (then the panel can't change it).
	TMDBToken() (set, inEnv bool)
	// SetTMDBToken tests, saves and applies a token; "" removes it. Its
	// error says what's wrong in plain words.
	SetTMDBToken(ctx context.Context, token string) (string, error)
}

// Uncallable is where the panel reads and changes whether this server can
// be called by other servers (Federation).
type Uncallable interface {
	FederationUncallable(ctx context.Context) (bool, error)
	// SetFederationUncallable saves it, and applies it now.
	SetFederationUncallable(ctx context.Context, on bool) error
}

// Jellyfin is where the panel reads and changes how Overfin reaches
// Jellyfin.
type Jellyfin interface {
	// Jellyfin is the address in effect, and whether the configuration
	// file sets it (then the panel can't change it).
	Jellyfin() (url string, inFile bool)
	// SetJellyfin tests and applies a new address for the same server.
	// Its error says what's wrong in plain words.
	SetJellyfin(ctx context.Context, url string) (string, error)
	// JellyfinAccess tells whether access to Jellyfin itself is open, and
	// since when.
	JellyfinAccess(ctx context.Context) (open bool, since time.Time, err error)
	// SetJellyfinAccess opens access, returning the account and its new
	// password (shown once), or closes it.
	SetJellyfinAccess(ctx context.Context, open bool) (name, password string, err error)
}

// Seerr is where the panel reads and changes Seerr's connection.
type Seerr interface {
	// Seerr is its address; empty when it isn't connected.
	Seerr() string
	// SetSeerr tests and applies an address and key (empty key: keep it);
	// both empty disconnects it. Its error says what's wrong in plain words.
	SetSeerr(ctx context.Context, url, key string) (string, error)
}

// Catalog says where the catalog's index stands.
type Catalog interface {
	Status(ctx context.Context) (catalog.Status, error)
}

// Tab is a switched-on module, as the control panel shows it.
type Tab struct {
	Name        string
	Description string
	// UI is the module's tab (panel.js and what it needs); nil if none.
	UI fs.FS
}

// Modules is where the panel finds the switched-on modules: their tabs and
// their control panel routes. It changes as modules are switched.
type Modules interface {
	Tabs() []Tab
	AdminRoutes() http.Handler
}

// Panel serves the control panel.
type Panel struct {
	// OwnPreviews says Overfin makes seek-bar previews itself (package
	// previews), next to its Jellyfin; else Jellyfin does.
	OwnPreviews bool
	// Version is this Overfin's, as apps read it (GET /apps/v1/server).
	Version  string
	Features Features
	// Jellyfin, when set, shows and changes how Overfin reaches Jellyfin.
	Jellyfin Jellyfin
	// Libraries, when set, manages the libraries of Overfin's Jellyfin.
	Libraries Libraries
	// Transcoding, when set, chooses the GPU Overfin's Jellyfin uses.
	Transcoding Transcoding
	// Catalog, when set, shows where the catalog's index stands.
	Catalog Catalog
	// Seerr, when set, shows and changes Seerr's connection.
	Seerr Seerr
	// TMDB, when set, says whether Overfin has a source for TMDB's data
	// (TMDB itself, or Seerr).
	TMDB func() bool
	// Engine is federation now, the MSFP engine: nil (or a nil func)
	// without the site's address.
	Engine func() *msfp.Engine
	// Uncallable, when set, reads and changes whether this server can't
	// be called (MSFP core section 7.5): its operator's setting, which
	// needs no site address.
	Uncallable Uncallable
	// TMDBTokens, when set, shows and changes the operator's TMDB token.
	TMDBTokens TMDBTokens
	// IntroSkipper, when set, shows Intro Skipper's state on Overfin's
	// Jellyfin, and installs it.
	IntroSkipper *introskipper.Installer
	// OnLanguage, when set, runs after TMDB's language changed.
	OnLanguage func()
	// SearchTMDB, when set, searches TMDB for films and series
	// (Identification); Images serves their posters; OnRetitled runs after
	// a title was identified by hand.
	SearchTMDB func(ctx context.Context, query string) ([]tmdb.Title, error)
	// EpisodeOrders, when set, reads what TMDB says of a series' episodes,
	// for the apps that import them (/apps/v1/episode-orders).
	EpisodeOrders func(ctx context.Context, tmdbID int) (*tmdb.EpisodeOrders, error)
	// ReadSeriesOrders, when set, reads a series' episode orders, TMDB's own
	// first, for the admin to choose among; ChooseSeriesOrder shows the
	// series as one has it ("": TMDB's own).
	ReadSeriesOrders  func(ctx context.Context, tmdbID int) ([]catalog.SeriesOrder, error)
	ChooseSeriesOrder func(ctx context.Context, tmdbID int, group string) error
	Images            *images.Pipeline
	OnRetitled        func()
	// TitleImages, when set, lists the images TMDB has of a film or a
	// series, for the metadata editor to choose from.
	TitleImages func(ctx context.Context, kind string, tmdbID int) (map[string][]tmdb.Image, error)
	// TMDBGenres, when set, lists TMDB's genres of a kind, for choosing
	// those the server leaves out.
	TMDBGenres func(ctx context.Context, kind string) ([]tmdb.Genre, error)
	Store      *store.Store
	// Provisioner is the one in effect now: Seerr and the features change
	// live.
	Provisioner func() *provision.Provisioner
	// Directory, when set, tells who the people behind accounts are. It
	// keeps what it read briefly (connector.Cache).
	Directory connector.Directory
	// Modules, when set, lists the switched-on modules for their tabs.
	Modules Modules
	// Provider signs admins in; its redirect URL is the panel's callback and
	// its groups claim is set.
	Provider *oidc.Provider
	// SiteAdmin, with managed sign-in, says who's signed in on the site
	// (their email; "" for nobody), whether they're an admin, and whether
	// they confirmed it's them in the last few minutes. Admins then sign in
	// to the panel through the site's own sign-in, not Provider.
	SiteAdmin func(r *http.Request) (email string, admin, fresh bool)
	// SiteOwner, with SiteAdmin, says whether the site's session in this
	// browser uses the admin's own account's owner profile (or they have
	// no account): another profile here shares their login.
	SiteOwner func(r *http.Request) bool
	// JellyfinBeside, on the backend: its Jellyfin runs beside it, in the
	// same container, and its address is nothing to set.
	JellyfinBeside bool
	// PanelAccount, on the backend, is the panel's own login: admins sign
	// in with it, not Provider nor the site's accounts.
	PanelAccount PanelAccountFunc
	// People, with managed sign-in, sends invitations by email; the People view
	// lists who may sign in.
	People People
	// Mail, with managed sign-in, shows and changes the SMTP server.
	Mail Mail
	// CodeMail, when set, emails federation pairing codes to other
	// servers' operators.
	CodeMail CodeMailer
	// FedChanges, when set, tells the federation page when anything
	// changed, so it reloads at once (fedChanges).
	FedChanges interface {
		Wait(ctx context.Context, after uint64) uint64
	}
	// Playing, when set, shows what's playing now and stops it (the live
	// view).
	Playing Playing
	// Notices, when set, tells of account events as the panel sets.
	Notices *notices.Notifier
	// Interests, when set, lists what profiles keep for later (the
	// watchlist), for the title valuation.
	Interests func(ctx context.Context) ([]store.ProfileTitle, error)
	// VisibleWishes, when set, keeps of wishes those their profiles may
	// see now: the others (a profile made kids or limited since) wait,
	// never handed to the app that fetches them nor counted in the
	// valuation.
	VisibleWishes func(ctx context.Context, wishes []store.Wish) ([]store.Wish, error)
	// IMDb, when set, keeps IMDb's data while the operator has it on: its
	// ratings then count in the valuation instead of TMDB's.
	IMDb *imdb.Keeper
	// Group is the identity provider group whose members are admins.
	Group  string
	Logger *slog.Logger

	valued measurement
	// appCalls limits each app key's calls; stats keeps watch statistics
	// a minute.
	appCalls appLimiter
	stats    statsCache

	mu         sync.Mutex
	sessions   map[string]*session // by token hash
	localTries localTries          // the panel's own login: failed tries
	pending    map[string]pending  // by state
	now        func() time.Time
}

// session is a signed-in admin. Kept in memory only: a restart signs
// admins out.
type session struct {
	name     string // shown in the panel only
	logID    string // how logs name the admin (rule 54)
	lastSeen time.Time
	expires  time.Time
	// With an identity provider: who signed in, and how to ask it again
	// whether they're still in the admin group (checked, when last).
	subject string
	refresh string
	checked time.Time
	asking  sync.Mutex // one question to the provider at a time
}

type pending struct {
	binding  string
	nonce    string
	verifier string
	ret      string
	started  time.Time
}

const (
	// Base names, as package cookie takes them.
	cookieName    = "overfin-admin"
	pendingCookie = "overfin-admin-auth"
	// sessionFor is how long an admin stays signed in at most; idleFor,
	// without any activity.
	sessionFor = 12 * time.Hour
	idleFor    = 30 * time.Minute
	pendingFor = 10 * time.Minute
)

func (p *Panel) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// Handler returns the panel's handler, with its guards, for its own
// listener: private addresses only.
func (p *Panel) Handler() http.Handler { return privateOnly(p.handler()) }

// SiteHandler returns the panel's handler for /admin/ (and /apps/) on the
// site's own address; with private, it answers private addresses only.
func (p *Panel) SiteHandler(private bool) http.Handler {
	if private {
		return privateOnly(p.handler())
	}
	return p.handler()
}

func (p *Panel) handler() http.Handler {
	mux := http.NewServeMux()
	ui, _ := fs.Sub(uiFiles, "dist")
	mux.Handle("GET /admin/", http.StripPrefix("/admin/", http.FileServerFS(noListing{ui})))
	mux.Handle("GET /admin/theme.css", theme.Handler())
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusFound)
	})
	mux.HandleFunc("GET /admin/login", p.login)
	mux.HandleFunc("POST /admin/login", p.localSignIn)
	mux.HandleFunc("GET /admin/login.css", serveLocalCSS)
	mux.HandleFunc("GET /admin/auth/callback", p.callback)
	mux.HandleFunc("GET /admin/auth/finish", p.finish)
	mux.HandleFunc("GET /admin/api/session", p.signedIn(p.whoami))
	mux.HandleFunc("GET /admin/api/features", p.signedIn(p.features))
	mux.HandleFunc("PUT /admin/api/features", p.signedIn(p.setFeatures))
	mux.HandleFunc("GET /admin/api/jellyfin", p.signedIn(p.jellyfin))
	mux.HandleFunc("GET /admin/api/catalog", p.signedIn(p.catalog))
	mux.HandleFunc("GET /admin/api/seerr", p.signedIn(p.seerr))
	mux.HandleFunc("PUT /admin/api/seerr", p.signedIn(p.setSeerr))
	mux.HandleFunc("GET /admin/api/ratings", p.signedIn(p.ratings))
	mux.HandleFunc("PUT /admin/api/ratings", p.signedIn(p.setRatings))
	mux.HandleFunc("GET /admin/api/genres-left-out", p.signedIn(p.genres))
	mux.HandleFunc("PUT /admin/api/genres-left-out", p.signedIn(p.setGenres))
	mux.HandleFunc("GET /admin/api/home", p.signedIn(p.home))
	mux.HandleFunc("PUT /admin/api/home", p.signedIn(p.setHome))
	mux.HandleFunc("GET /admin/api/title-pages", p.signedIn(p.titlePages))
	mux.HandleFunc("PUT /admin/api/title-pages", p.signedIn(p.setTitlePages))
	mux.HandleFunc("PUT /admin/api/jellyfin", p.signedIn(p.setJellyfin))
	mux.HandleFunc("PUT /admin/api/jellyfin/access", p.signedIn(p.setJellyfinAccess))
	mux.HandleFunc("PUT /admin/api/tmdb-token", p.signedIn(p.setTMDBToken))
	mux.HandleFunc("GET /admin/api/branding", p.signedIn(p.branding))
	mux.HandleFunc("PUT /admin/api/branding", p.signedIn(p.setBranding))
	mux.HandleFunc("GET "+brandingFiles+"{kind}", p.signedIn(p.brandingFile))
	mux.HandleFunc("PUT "+brandingFiles+"{kind}", p.signedIn(p.uploadBrandingFile))
	mux.HandleFunc("DELETE "+brandingFiles+"{kind}", p.signedIn(p.removeBrandingFile))
	mux.HandleFunc("GET /admin/api/intro-skipper", p.signedIn(p.introSkipper))
	mux.HandleFunc("POST /admin/api/intro-skipper", p.signedIn(p.installIntroSkipper))
	mux.HandleFunc("DELETE /admin/api/intro-skipper", p.signedIn(p.removeIntroSkipper))
	mux.HandleFunc("GET /admin/api/languages", p.signedIn(p.languages))
	mux.HandleFunc("PUT /admin/api/languages", p.signedIn(p.setLanguages))
	mux.HandleFunc("GET /admin/api/transcoding", p.signedIn(p.transcoding))
	mux.HandleFunc("POST /admin/api/transcoding/test", p.signedIn(p.testTranscoding))
	mux.HandleFunc("GET /admin/api/transcoding/test", p.signedIn(p.transcodingTest))
	mux.HandleFunc("PUT /admin/api/transcoding", p.signedIn(p.setTranscoding))
	mux.HandleFunc("GET /admin/api/previews", p.signedIn(p.previews))
	mux.HandleFunc("PUT /admin/api/previews", p.signedIn(p.setPreviews))
	mux.HandleFunc("GET /admin/api/libraries", p.signedIn(p.libraries))
	mux.HandleFunc("POST /admin/api/libraries", p.signedIn(p.addLibrary))
	mux.HandleFunc("PATCH /admin/api/libraries/{name}", p.signedIn(p.changeLibrary))
	mux.HandleFunc("DELETE /admin/api/libraries/{name}", p.signedIn(p.removeLibrary))
	mux.HandleFunc("POST /admin/api/libraries/scan", p.signedIn(p.scanLibraries))
	mux.HandleFunc("GET /admin/api/folders", p.signedIn(p.browseFolders))
	mux.HandleFunc("POST /admin/api/logout", p.logout)
	mux.HandleFunc("GET /admin/api/accounts", p.signedIn(p.accounts))
	mux.HandleFunc("GET /admin/api/news", p.signedIn(p.news))
	mux.HandleFunc("PATCH /admin/api/accounts/{id}", p.signedIn(p.changeAccount))
	mux.HandleFunc("DELETE /admin/api/accounts/{id}", p.signedIn(p.deleteAccount))
	mux.HandleFunc("DELETE /admin/api/accounts/{id}/sessions/{session}", p.signedIn(p.endSession))
	mux.HandleFunc("DELETE /admin/api/accounts/{id}/history-copy", p.signedIn(p.allowHistoryCopy))
	mux.HandleFunc("POST /admin/api/profiles/{id}/unlock-pin", p.signedIn(p.unlockPIN))
	if p.Playing != nil {
		mux.HandleFunc("GET /admin/api/playing", p.signedIn(p.playing))
		mux.HandleFunc("POST /admin/api/playing/{id}/stop", p.signedIn(p.stopPlaying))
	}
	if p.Notices != nil {
		mux.HandleFunc("GET /admin/api/notices", p.signedIn(p.noticeSettings))
		mux.HandleFunc("PUT /admin/api/notices", p.signedIn(p.setNoticeSettings))
		mux.HandleFunc("POST /admin/api/notices/test", p.signedIn(p.testNotices))
		mux.HandleFunc("POST /admin/api/notices/secret", p.signedIn(p.newNoticeSecret))
		mux.HandleFunc("DELETE /admin/api/notices/secret", p.signedIn(p.dropNoticeSecret))
	}
	mux.HandleFunc("GET /admin/api/categories", p.signedIn(p.categories))
	mux.HandleFunc("POST /admin/api/categories", p.signedIn(p.createCategory))
	mux.HandleFunc("POST /admin/api/categories/preview", p.signedIn(p.previewCategory))
	mux.HandleFunc("PUT /admin/api/categories/order", p.signedIn(p.orderCategories))
	mux.HandleFunc("PUT /admin/api/categories/libraries", p.signedIn(p.setLibrariesShown))
	mux.HandleFunc("PUT /admin/api/categories/{id}", p.signedIn(p.changeCategory))
	mux.HandleFunc("DELETE /admin/api/categories/{id}", p.signedIn(p.deleteCategory))
	mux.HandleFunc("GET /admin/api/apps", p.signedIn(p.appKeys))
	mux.HandleFunc("POST /admin/api/apps", p.signedIn(p.createAppKey))
	mux.HandleFunc("DELETE /admin/api/apps/{id}", p.signedIn(p.deleteAppKey))
	mux.HandleFunc("GET /admin/api/federation", p.signedIn(p.federation))
	mux.HandleFunc("PUT /admin/api/federation/uncallable", p.signedIn(p.setUncallable))
	mux.HandleFunc("POST /admin/api/federation/codes", p.signedIn(p.createPairingCode))
	mux.HandleFunc("DELETE /admin/api/federation/codes/{id}", p.signedIn(p.deletePairingCode))
	mux.HandleFunc("GET /admin/api/federation/codes/{id}/text", p.signedIn(p.codeText))
	mux.HandleFunc("POST /admin/api/federation/codes/{id}/email", p.signedIn(p.emailCode))
	mux.HandleFunc("GET /admin/api/federation/changes", p.signedIn(p.fedChanges))
	mux.HandleFunc("POST /admin/api/federation/preview", p.signedIn(p.previewPairingCode))
	mux.HandleFunc("POST /admin/api/federation/peers", p.signedIn(p.usePairingCode))
	mux.HandleFunc("POST /admin/api/federation/peers/{id}/accept", p.signedIn(p.acceptPeer))
	mux.HandleFunc("POST /admin/api/federation/peers/{id}/check", p.signedIn(p.checkPeer))
	mux.HandleFunc("DELETE /admin/api/federation/peers/{id}", p.signedIn(p.endPeer))
	mux.HandleFunc("GET /admin/api/federation/peers/{id}/cuts", p.signedIn(p.peerCuts))
	mux.HandleFunc("POST /admin/api/federation/peers/{id}/individual", p.signedIn(p.pairDirectly))
	mux.HandleFunc("POST /admin/api/federation/peers/{id}/unpair", p.signedIn(p.unpair))
	mux.HandleFunc("POST /admin/api/federation/peers/{id}/refuse", p.signedIn(p.refuseDirect))
	mux.HandleFunc("POST /admin/api/federation/peers/{id}/block", p.signedIn(p.blockPeer))
	mux.HandleFunc("GET /admin/api/federation/peers/{id}/sharing", p.signedIn(p.sharing))
	mux.HandleFunc("PUT /admin/api/federation/peers/{id}/sharing", p.signedIn(p.setSharing))
	mux.HandleFunc("POST /admin/api/federation/peers/{id}/confirm-key", p.signedIn(p.confirmPeerKey))
	mux.HandleFunc("DELETE /admin/api/federation/peers/{id}/refused", p.signedIn(p.dismissRefusedKey))
	mux.HandleFunc("POST /admin/api/federation/next-key/export", p.signedIn(p.exportNextKey))
	mux.HandleFunc("DELETE /admin/api/federation/next-key", p.signedIn(p.deleteNextKey))
	mux.HandleFunc("POST /admin/api/federation/key/rotate", p.signedIn(p.rotateKey))
	mux.HandleFunc("POST /admin/api/federation/key/revoke", p.signedIn(p.revokeKey))
	// Groups (MSFP groups part).
	mux.HandleFunc("POST /admin/api/federation/groups", p.signedIn(p.createGroup))
	mux.HandleFunc("PUT /admin/api/federation/groups/{id}", p.signedIn(p.setGroupSettings))
	mux.HandleFunc("PUT /admin/api/federation/groups/{id}/answer", p.signedIn(p.setGroupAnswer))
	mux.HandleFunc("GET /admin/api/federation/groups/{id}/sharing", p.signedIn(p.groupSharing))
	mux.HandleFunc("GET /admin/api/federation/groups/{id}/shows", p.signedIn(p.groupShows))
	mux.HandleFunc("PUT /admin/api/federation/groups/{id}/shows", p.signedIn(p.setGroupShows))
	mux.HandleFunc("GET /admin/api/federation/libraries", p.signedIn(p.ourLibraries))
	mux.HandleFunc("PUT /admin/api/federation/groups/{id}/sharing", p.signedIn(p.setGroupSharing))
	mux.HandleFunc("PUT /admin/api/federation/groups/{id}/admins/{member}", p.signedIn(p.setGroupAdmin))
	mux.HandleFunc("PUT /admin/api/federation/groups/{id}/heir", p.signedIn(p.setGroupHeir))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/give", p.signedIn(p.giveGroup))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/bans", p.signedIn(p.banGroupMember))
	mux.HandleFunc("DELETE /admin/api/federation/groups/{id}/bans/{member}", p.signedIn(p.unbanGroupMember))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/blocks", p.signedIn(p.blockGroupMember))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/requests/{mail}/accept", p.signedIn(p.acceptGroupRequest))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/requests/{mail}/refuse", p.signedIn(p.refuseGroupRequest))
	mux.HandleFunc("DELETE /admin/api/federation/groups/{id}/refusals/{member}", p.signedIn(p.liftGroupRefusal))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/joins/{peer}/accept", p.signedIn(p.acceptGroupJoin))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/joins/{peer}/refuse", p.signedIn(p.refuseGroupJoin))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/asks/{member}", p.signedIn(p.askGroupMember))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/leave", p.signedIn(p.leaveGroup))
	mux.HandleFunc("POST /admin/api/federation/groups/{id}/dissolve", p.signedIn(p.dissolveGroup))
	// What apps read with their keys (no admin sign-in: the key says who).
	mux.HandleFunc("GET /apps/v1/watch-stats", p.watchStats)
	mux.HandleFunc("GET /apps/v1/titles", p.appTitles)
	mux.HandleFunc("GET /apps/v1/history", p.appHistory)
	mux.HandleFunc("GET /apps/v1/measures", p.appMeasures)
	mux.HandleFunc("POST /apps/v1/departures", p.appDepartures)
	mux.HandleFunc("GET /apps/v1/server", p.appServer)
	mux.HandleFunc("GET /apps/v1/categories", p.appCategories)
	mux.HandleFunc("GET /apps/v1/episode-orders", p.appEpisodeOrders)
	mux.HandleFunc("GET /apps/v1/wishes", p.appWishes)
	mux.HandleFunc("POST /apps/v1/wishes/status", p.appWishStatus)
	mux.HandleFunc("GET /admin/api/valuation", p.signedIn(p.valuationSettings))
	mux.HandleFunc("GET /admin/api/measures", p.signedIn(p.measures))
	mux.HandleFunc("PUT /admin/api/valuation", p.signedIn(p.setValuation))
	mux.HandleFunc("POST /admin/api/valuation/preview", p.signedIn(p.valuationPreview))
	mux.HandleFunc("GET /admin/api/identification", p.signedIn(p.identification))
	mux.HandleFunc("POST /admin/api/identification/search", p.signedIn(p.identificationSearch))
	mux.HandleFunc("PUT /admin/api/identification/{id}", p.signedIn(p.identify))
	mux.HandleFunc("DELETE /admin/api/identification/{id}", p.signedIn(p.unidentify))
	mux.HandleFunc("GET /admin/api/identification/{id}/orders", p.signedIn(p.seriesOrders))
	mux.HandleFunc("PUT /admin/api/identification/{id}/order", p.signedIn(p.chooseSeriesOrder))
	mux.HandleFunc("GET /admin/api/posters/{id}", p.signedIn(p.poster))
	mux.HandleFunc("GET /admin/api/metadata/{kind}/{tmdb}", p.signedIn(p.metadata))
	mux.HandleFunc("GET /admin/api/metadata/{kind}/{tmdb}/images", p.signedIn(p.metadataImages))
	mux.HandleFunc("PUT /admin/api/metadata/{kind}/{tmdb}", p.signedIn(p.setMetadata))
	mux.HandleFunc("DELETE /admin/api/metadata/{kind}/{tmdb}/{field}/{language}", p.signedIn(p.unsetMetadata))
	mux.HandleFunc("POST "+metadataUploads+"{type}", p.signedIn(p.uploadMetadataImage))
	mux.HandleFunc("GET /admin/api/artwork/{id}", p.signedIn(p.artwork))
	mux.HandleFunc("GET /admin/api/modules", p.signedIn(p.moduleTabs))
	if p.People != nil {
		mux.HandleFunc("GET /admin/api/people", p.signedIn(p.people))
		mux.HandleFunc("POST /admin/api/people", p.signedIn(p.addPerson))
		mux.HandleFunc("PATCH /admin/api/people/{id}", p.signedIn(p.changePerson))
		mux.HandleFunc("POST /admin/api/people/{id}/setup-link", p.signedIn(p.setupLink))
		mux.HandleFunc("DELETE /admin/api/people/{id}/setup-link", p.signedIn(p.cancelSetupLink))
		mux.HandleFunc("GET /admin/api/registration", p.signedIn(p.registration))
		mux.HandleFunc("PUT /admin/api/registration", p.signedIn(p.setRegistration))
		mux.HandleFunc("POST /admin/api/registration/send", p.signedIn(p.sendInvitation))
		mux.HandleFunc("DELETE /admin/api/people/{id}", p.signedIn(p.removePerson))
	}
	if p.Mail != nil {
		mux.HandleFunc("GET /admin/api/mail", p.signedIn(p.mail))
		mux.HandleFunc("PUT /admin/api/mail", p.signedIn(p.setMail))
		mux.HandleFunc("GET /admin/api/mail/templates", p.signedIn(p.mailTemplates))
		mux.HandleFunc("POST /admin/api/mail/templates/{name}/test", p.signedIn(p.sendSample))
	}
	// Modules' own control panel routes, as currently switched on.
	modulesAPI := p.signedIn(func(w http.ResponseWriter, r *http.Request, _ *session) {
		if p.Modules == nil {
			http.NotFound(w, r)
			return
		}
		p.Modules.AdminRoutes().ServeHTTP(w, r)
	})
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		mux.Handle(method+" /admin/api/modules/", modulesAPI)
	}
	mux.HandleFunc("GET /admin/modules/{name}/{file...}", p.signedIn(p.moduleFile))
	mux.HandleFunc("GET /admin/api/templates", p.signedIn(p.templates))
	mux.HandleFunc("POST /admin/api/templates", p.signedIn(p.createTemplate))
	mux.HandleFunc("PUT /admin/api/templates/{id}", p.signedIn(p.updateTemplate))
	mux.HandleFunc("DELETE /admin/api/templates/{id}", p.signedIn(p.deleteTemplate))
	return sameOrigin(headers(mux))
}

// ---- Guards -----------------------------------------------------------------

// PrivateOnly is privateOnly, for a listener serving more than the panel.
func PrivateOnly(next http.Handler) http.Handler { return privateOnly(next) }

// privateOnly refuses clients that aren't on a private address, and requests
// relayed for one that isn't: whatever path the operator chose (LAN, VPN,
// SSH tunnel), the panel never answers the internet.
func privateOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !FromPrivate(r) {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// FromPrivate reports whether a request comes from a private address, and
// was relayed, if at all, for private addresses only: whether privateOnly
// lets it through.
func FromPrivate(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && config.PrivateAddr(peer.Addr()) && relayedPrivately(r.Header)
}

// relayedPrivately reports whether every address a proxy says it relayed
// for is private. Anything unreadable counts as public.
func relayedPrivately(h http.Header) bool {
	var addrs []string
	for _, v := range h.Values("X-Forwarded-For") {
		addrs = append(addrs, strings.Split(v, ",")...)
	}
	addrs = append(addrs, h.Values("X-Real-Ip")...)
	for _, v := range h.Values("Forwarded") {
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' }) {
			if k, val, ok := strings.Cut(strings.TrimSpace(part), "="); ok && strings.EqualFold(k, "for") {
				val = strings.Trim(val, `"`)
				if strings.HasPrefix(val, "[") {
					val, _, _ = strings.Cut(strings.TrimPrefix(val, "["), "]")
				} else if host, _, ok := strings.Cut(val, ":"); ok && strings.Count(val, ":") == 1 {
					val = host
				}
				addrs = append(addrs, val)
			}
		}
	}
	for _, a := range addrs {
		ip, err := netip.ParseAddr(strings.TrimSpace(a))
		if err != nil || !config.PrivateAddr(ip) {
			return false
		}
	}
	return true
}

// sameOrigin accepts only same-origin requests, except the identity
// provider's return to the callback; changes must be JSON (the panel's own
// sign-in form aside).
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "same-origin", "none":
		default:
			if !(r.Method == http.MethodGet && r.URL.Path == "/admin/auth/callback") {
				http.Error(w, "Cross-site requests are not allowed", http.StatusForbidden)
				return
			}
		}
		// Requests with a body must be JSON, which HTML forms can't send,
		// except branding files and titles' images, which carry an image
		// type (neither can a form). DELETE has no body, and browsers never
		// send it cross-site without the server's consent.
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			switch {
			case mt == "application/json":
				r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			case mt == "application/x-www-form-urlencoded" && r.Method == http.MethodPost && r.URL.Path == "/admin/login":
				// The panel's own sign-in form (on the backend): it opens a
				// session, changes nothing; cross-site posts are refused
				// above, and by its own Origin check.
				r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
			case strings.HasPrefix(mt, "image/") && r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, brandingFiles):
				r.Body = http.MaxBytesReader(w, r.Body, maxBrandingFile)
			case strings.HasPrefix(mt, "image/") && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, metadataUploads):
				r.Body = http.MaxBytesReader(w, r.Body, maxTitleUpload)
			default:
				http.Error(w, "Requests must be JSON", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// ---- Sign-in ----------------------------------------------------------------

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return string(sum[:])
}

func (p *Panel) current(r *http.Request) *session {
	c, err := cookie.Get(r, cookieName)
	if err != nil || len(c.Value) > 64 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	key := hashToken(c.Value)
	s, ok := p.sessions[key]
	now := p.clock()
	if !ok || !now.Before(s.expires) || now.Sub(s.lastSeen) > idleFor {
		delete(p.sessions, key)
		return nil
	}
	// The panel asking in the background (news) isn't someone here: it
	// doesn't keep a forgotten tab signed in (rule 81's idle limit).
	if r.Header.Get(backgroundHeader) != "1" {
		s.lastSeen = now
	}
	return s
}

// backgroundHeader marks a request the panel makes by itself, not for
// someone using it.
const backgroundHeader = "Overfin-Background"

// signedIn lets only signed-in admins through.
func (p *Panel) signedIn(h func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := p.current(r)
		if s != nil && p.SiteAdmin != nil {
			// Still the same admin on the site, on their own profile:
			// signing out there, losing the admin flag, or handing the
			// browser over on another profile ends the panel's session too.
			email, isAdmin, _ := p.SiteAdmin(r)
			if email != s.name || !isAdmin || (p.SiteOwner != nil && !p.SiteOwner(r)) {
				c, _ := cookie.Get(r, cookieName)
				p.mu.Lock()
				delete(p.sessions, hashToken(c.Value))
				p.mu.Unlock()
				s = nil
			}
		}
		if s != nil && !p.stillInGroup(r, s) {
			c, _ := cookie.Get(r, cookieName)
			p.mu.Lock()
			delete(p.sessions, hashToken(c.Value))
			p.mu.Unlock()
			s = nil
		}
		if s == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"type": "not-authenticated", "loginUrl": "/admin/login"})
			return
		}
		// How long the session has left, as of now, for the panel to sign
		// itself out when it's over instead of finding out on a save.
		p.mu.Lock()
		left := min(idleFor, s.expires.Sub(p.clock()))
		p.mu.Unlock()
		w.Header().Set("Overfin-Session-Left", strconv.Itoa(max(0, int(left.Seconds()))))
		h(w, r, s)
	}
}

// groupRecheck is how often the identity provider is asked again whether
// a panel session's admin is still in the admin group; groupGrace, how
// long the provider may fail to answer before the session ends.
const (
	groupRecheck = 5 * time.Minute
	groupGrace   = 30 * time.Minute
)

// stillInGroup reports whether a panel session signed in with the identity
// provider is still its admin group's: asked again every groupRecheck.
// Refused, or out of the group, the session ends at once; the provider out
// of reach, it lasts groupGrace. Sessions from the site are checked there.
func (p *Panel) stillInGroup(r *http.Request, s *session) bool {
	if s.refresh == "" || p.Provider == nil {
		return true
	}
	s.asking.Lock()
	defer s.asking.Unlock()
	now := p.clock()
	if now.Sub(s.checked) < groupRecheck {
		return true
	}
	got, err := p.Provider.Refresh(r.Context(), s.refresh, s.subject)
	switch {
	case errors.Is(err, oidc.ErrRevoked):
		p.Logger.Info("admin session ended: the identity provider refused it", "by", s.logID)
		return false
	case errors.Is(err, oidc.ErrUnverified):
		// The provider answered, with something that doesn't check out: no
		// grace (that's for a provider out of reach).
		p.Logger.Warn("admin session ended: the identity provider's new ID token doesn't check out", "by", s.logID, "err", err)
		return false
	case err != nil || got.Groups == nil:
		if now.Sub(s.checked) < groupGrace {
			p.Logger.Warn("asking the identity provider about an admin session failed; still accepting it for now", "err", err)
			return true
		}
		p.Logger.Warn("admin session ended: the identity provider couldn't confirm its admin group", "err", err)
		return false
	case !slices.Contains(got.Groups, p.Group):
		p.Logger.Info("admin session ended: no longer in the admin group", "by", s.logID)
		return false
	}
	s.refresh, s.checked = got.RefreshToken, now
	return true
}

// safeReturn accepts only a path inside the panel.
func safeReturn(s string) string {
	if !strings.HasPrefix(s, "/admin/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\\x00\r\n") || len(s) > 512 {
		return "/admin/"
	}
	return s
}

// login sends the browser to the identity provider for a new login, every
// time: signing in to the panel is always a fresh login.
func (p *Panel) login(w http.ResponseWriter, r *http.Request) {
	if p.PanelAccount != nil {
		p.localLogin(w, r)
		return
	}
	if p.SiteAdmin != nil {
		p.siteLogin(w, r)
		return
	}
	pd := pending{binding: oidc.Random(32), nonce: oidc.Random(32), verifier: oidc.Random(32),
		ret: safeReturn(r.URL.Query().Get("return")), started: p.clock()}
	state := oidc.Random(32)
	// Groups come with "profile" (Authentik) or "groups" (Pocket ID).
	target, err := p.Provider.AuthURL(r.Context(), state, pd.nonce, pd.verifier, true, "profile", "groups")
	if err != nil {
		p.Logger.Error("admin sign-in: identity provider unavailable", "err", err)
		http.Error(w, "The identity provider is unavailable", http.StatusServiceUnavailable)
		return
	}
	p.mu.Lock()
	if p.pending == nil {
		p.pending = map[string]pending{}
	}
	for k, v := range p.pending {
		if p.clock().Sub(v.started) > pendingFor {
			delete(p.pending, k)
		}
	}
	// Full: the oldest goes, so a burst of sign-ins started and never
	// finished can't turn away every admin until they expire (the browser
	// is sent on either way, and would only find it gone).
	if len(p.pending) >= 1000 {
		oldest := ""
		for k, v := range p.pending {
			if oldest == "" || v.started.Before(p.pending[oldest].started) {
				oldest = k
			}
		}
		delete(p.pending, oldest)
	}
	p.pending[state] = pd
	p.mu.Unlock()
	cookie.Set(w, r, &http.Cookie{Name: pendingCookie, Value: pd.binding, MaxAge: int(pendingFor.Seconds())})
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// callback bounces the provider's answer to finish with a same-origin
// navigation, so the browser sends the pending cookie.
func (p *Panel) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	next := url.Values{}
	for _, k := range []string{"state", "code", "error"} {
		if v := q.Get(k); v != "" && len(v) <= 2048 {
			next.Set(k, v)
		}
	}
	target := html.EscapeString("/admin/auth/finish?" + next.Encode())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=` +
		target + `"><title>Signing in…</title><a href="` + target + `">Continue</a>`))
}

func (p *Panel) finish(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.mu.Lock()
	pd, ok := p.pending[q.Get("state")]
	delete(p.pending, q.Get("state"))
	p.mu.Unlock()
	c, err := cookie.Get(r, pendingCookie)
	if !ok || err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(pd.binding)) != 1 ||
		p.clock().Sub(pd.started) > pendingFor {
		http.Error(w, "This sign-in has expired; start again", http.StatusNotFound)
		return
	}
	cookie.Set(w, r, &http.Cookie{Name: pendingCookie, Value: "", MaxAge: -1})
	// Shown, not retried: starting over would loop on a provider that
	// refuses every time.
	if code, refused := oidc.Refused(q); refused {
		p.Logger.Warn("admin sign-in refused by the identity provider", "error", code)
		http.Error(w, "The identity provider refused the sign-in ("+code+"). The log says more.", http.StatusForbidden)
		return
	}
	login, err := p.Provider.Exchange(r.Context(), q.Get("code"), pd.verifier, pd.nonce)
	if err != nil {
		p.Logger.Warn("admin sign-in not accepted", "err", err)
		http.Error(w, "The sign-in could not be confirmed", http.StatusForbidden)
		return
	}
	if !slices.Contains(login.Groups, p.Group) {
		if login.Groups == nil {
			p.Logger.Warn("admin sign-in refused: the login token carries no groups; "+
				"have the identity provider include them (with Authentik: the 'profile' scope mapping)",
				"claim", p.Provider.GroupsClaim)
		} else {
			p.Logger.Warn("admin sign-in refused: not in the admin group", "adminGroup", p.Group, "groups", login.Groups)
		}
		http.Error(w, "This account is not an administrator of this server", http.StatusForbidden)
		return
	}
	if login.AuthTime.Before(pd.started.Add(-5 * time.Second)) {
		p.Logger.Warn("admin sign-in: the identity provider reported an old login",
			"started", pd.started.UTC().Format(time.RFC3339), "loginTime", login.AuthTime.UTC().Format(time.RFC3339))
		http.Error(w, "The identity provider didn't ask for a new login", http.StatusForbidden)
		return
	}
	s := p.startSession(w, r, login.Name, login.Subject)
	if login.RefreshToken != "" {
		p.mu.Lock()
		s.subject, s.refresh, s.checked = login.Subject, login.RefreshToken, p.clock()
		p.mu.Unlock()
	}
	http.Redirect(w, r, pd.ret, http.StatusSeeOther)
}

// siteLogin lets in an admin signed in on the site, once they confirmed
// it's them: whoever isn't signed in goes to the site's sign-in, and an
// admin who hasn't confirmed lately, to confirm. Both come back here.
func (p *Panel) siteLogin(w http.ResponseWriter, r *http.Request) {
	ret := safeReturn(r.URL.Query().Get("return"))
	back := "/admin/login?" + url.Values{"return": {ret}}.Encode()
	email, isAdmin, fresh := p.SiteAdmin(r)
	switch {
	case email == "":
		http.Redirect(w, r, "/signin?"+url.Values{"return": {back}}.Encode(), http.StatusSeeOther)
	case !isAdmin:
		p.Logger.Warn("admin sign-in refused: not an admin")
		http.Error(w, "This account is not an administrator of this server", http.StatusForbidden)
	case p.SiteOwner != nil && !p.SiteOwner(r):
		p.Logger.Warn("admin sign-in refused: another profile than the account owner's is in use")
		http.Error(w, "Switch to your own profile on the site (the account owner's), then open the control panel again.", http.StatusForbidden)
	case !fresh:
		http.Redirect(w, r, "/signin?"+url.Values{"fresh": {"1"}, "return": {back}}.Encode(), http.StatusSeeOther)
	default:
		// Logs name the admin by their subject's keyed hash, never by
		// their email (rule 54).
		subject := ""
		if p.Store != nil {
			if u, err := p.Store.UserByEmail(r.Context(), email); err == nil {
				subject = u.Subject
			}
		}
		p.startSession(w, r, email, subject)
		http.Redirect(w, r, ret, http.StatusSeeOther)
	}
}

// startSession signs an admin in to the panel. name is shown in the panel;
// logs name the admin by a keyed hash of their subject.
func (p *Panel) startSession(w http.ResponseWriter, r *http.Request, name, subject string) *session {
	token := oidc.Random(32)
	now := p.clock()
	p.mu.Lock()
	if p.sessions == nil {
		p.sessions = map[string]*session{}
	}
	for k, s := range p.sessions {
		if !now.Before(s.expires) {
			delete(p.sessions, k)
		}
	}
	s := &session{name: name, logID: p.logID(subject), lastSeen: now, expires: now.Add(sessionFor)}
	p.sessions[hashToken(token)] = s
	p.mu.Unlock()
	cookie.Set(w, r, &http.Cookie{Name: cookieName, Value: token, MaxAge: int(sessionFor.Seconds())})
	p.Logger.Info("admin signed in", "by", s.logID)
	return s
}

// logID is how the panel's logs name a user, an account or the admin: the
// keyed hash logs use everywhere (SECURITY.md rule 54). Without a
// provisioner or a subject, logs don't name them at all.
func (p *Panel) logID(id string) string {
	if p.Provisioner == nil || id == "" {
		return ""
	}
	prov := p.Provisioner()
	if prov == nil {
		return ""
	}
	return prov.LogID(id)
}

func (p *Panel) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := cookie.Get(r, cookieName); err == nil {
		p.mu.Lock()
		delete(p.sessions, hashToken(c.Value))
		p.mu.Unlock()
	}
	cookie.Set(w, r, &http.Cookie{Name: cookieName, Value: "", MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

// ---- API --------------------------------------------------------------------

// whoami is who's signed in, with every language's name (lang.List): the
// panel names languages as the site and the player do.
func (p *Panel) whoami(w http.ResponseWriter, r *http.Request, s *session) {
	writeJSON(w, http.StatusOK, map[string]any{"name": s.name, "languages": lang.List()})
}

// pluginInfo describes a plugin for the panel.
type pluginInfo struct {
	Name        string   `json:"name"`
	Needs       []string `json:"needs,omitempty"`
	Description string   `json:"description,omitempty"`
	// Settings are a module's own, shown with it.
	Settings []config.Setting `json:"settings,omitempty"`
}

func (p *Panel) features(w http.ResponseWriter, r *http.Request, s *session) {
	var plugins []pluginInfo
	for name, needs := range config.KnownPlugins {
		if slices.Contains(config.AlwaysOn, name) {
			continue // nothing to switch
		}
		plugins = append(plugins, pluginInfo{Name: name, Needs: needs, Description: config.PluginDescriptions[name],
			Settings: config.PluginSettings[name]})
	}
	slices.SortFunc(plugins, func(a, b pluginInfo) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, map[string]any{
		"features": p.Features.Features(),
		"defaults": config.DefaultFeatures(),
		"plugins":  plugins,
	})
}

// settingLabels turn the settings' keys in the configuration's errors into
// what the Features page calls them.
var settingLabels = strings.NewReplacer(
	"config: ", "",
	"limits.pin_attempts", "Wrong PINs before a lock",
	"limits.max_transcodes_total", "Transcodes on the server",
	"limits.max_bitrate_kbps", "The bitrate cap",
	"limits.on_limit", "One stream too many",
	"limits.original_file", "Players may get the original file",
	"wishes.to", "Wishes go to",
	"wishes.kept_days", "Kept after arriving (days)",
	"wishes.per_day", "Wishes a day",
	"plugins.enable:", "Features:",
)

// inWords says a configuration error to an admin in the panel's words:
// "Wrong PINs before a lock must be between 3 and 10.", not
// "config: limits.pin_attempts must be between 3 and 10". Each problem
// is a sentence of its own.
func inWords(err error) string {
	var out []string
	for _, line := range strings.Split(err.Error(), "\n") {
		line = strings.TrimSpace(settingLabels.Replace(line))
		if line == "" {
			continue
		}
		r, size := utf8.DecodeRuneInString(line)
		line = string(unicode.ToUpper(r)) + line[size:]
		if !strings.HasSuffix(line, ".") {
			line += "."
		}
		out = append(out, line)
	}
	return strings.Join(out, " ")
}

func (p *Panel) setFeatures(w http.ResponseWriter, r *http.Request, s *session) {
	var f config.Features
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "not valid feature settings"})
		return
	}
	if err := p.Features.SetFeatures(r.Context(), f); err != nil {
		// Validation errors name the setting and why; they carry no
		// secrets, and only admins see them.
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": inWords(err)})
		return
	}
	p.Logger.Info("feature settings changed in the control panel")
	writeJSON(w, http.StatusOK, map[string]any{"features": p.Features.Features()})
}

func (p *Panel) jellyfin(w http.ResponseWriter, r *http.Request, s *session) {
	if p.Jellyfin == nil {
		http.NotFound(w, r)
		return
	}
	url, inFile := p.Jellyfin.Jellyfin()
	open, since, err := p.Jellyfin.JellyfinAccess(r.Context())
	if err != nil {
		p.Logger.Error("reading Jellyfin's access failed", "err", err)
	}
	access := map[string]any{"open": open}
	if open {
		access["since"] = since
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": url, "inFile": inFile, "beside": p.JellyfinBeside, "access": access})
}

func (p *Panel) catalog(w http.ResponseWriter, r *http.Request, s *session) {
	if p.Catalog == nil {
		http.NotFound(w, r)
		return
	}
	st, err := p.Catalog.Status(r.Context())
	if err != nil {
		p.Logger.Error("reading the catalog's status failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (p *Panel) seerr(w http.ResponseWriter, r *http.Request, s *session) {
	if p.Seerr == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": p.Seerr.Seerr()})
}

func (p *Panel) setSeerr(w http.ResponseWriter, r *http.Request, s *session) {
	if p.Seerr == nil {
		http.NotFound(w, r)
		return
	}
	var req struct {
		URL string `json:"url"`
		Key string `json:"key"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "not a valid request"})
		return
	}
	summary, err := p.Seerr.SetSeerr(r.Context(), req.URL, req.Key)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"summary": summary, "url": p.Seerr.Seerr()})
}

// ratingsJSON is where Overfin's own ratings stand: the ratings country,
// those TMDB has scales for, and how many of the library's titles have
// their certifications fetched. Without a source for TMDB's data, kids
// profiles see nothing.
type ratingsJSON struct {
	// Country is the ratings country that applies, "" none; Chosen is the
	// operator's choice, "" to follow the server's country (Server, ""
	// when there's none): Region is that country when Overfin reads its
	// ratings, else "".
	Country   string   `json:"country"`
	Chosen    string   `json:"chosen"`
	Server    string   `json:"server"`
	Region    string   `json:"region"`
	Countries []string `json:"countries"`
	// Shown is which titles no library has are shown: all, released,
	// home (see store.TitlesShown).
	Shown   string `json:"shown"`
	Fetched int    `json:"fetched"`
	Total   int    `json:"total"`
	Source  bool   `json:"source"`
	// Token is whether the operator gave TMDB's token, and whether the
	// environment sets it.
	Token struct {
		Set   bool `json:"set"`
		InEnv bool `json:"inEnv"`
	} `json:"token"`
}

func (p *Panel) ratingsState(ctx context.Context) (ratingsJSON, error) {
	out := ratingsJSON{Source: p.TMDB != nil && p.TMDB()}
	if p.TMDBTokens != nil {
		out.Token.Set, out.Token.InEnv = p.TMDBTokens.TMDBToken()
	}
	var err error
	if out.Country, err = p.Store.RatingsCountry(ctx); err != nil {
		return out, err
	}
	if out.Chosen, _, err = p.Store.ChosenRatingsCountry(ctx); err != nil {
		return out, err
	}
	if out.Server, err = p.Store.ServerCountry(ctx); err != nil {
		return out, err
	}
	if out.Region, err = p.Store.CountryRatingsCountry(ctx); err != nil {
		return out, err
	}
	if out.Countries, err = p.Store.RatingCountries(ctx); err != nil {
		return out, err
	}
	if out.Countries == nil {
		out.Countries = []string{}
	}
	if out.Shown, err = p.Store.TitlesShown(ctx); err != nil {
		return out, err
	}
	out.Fetched, out.Total, err = p.Store.RatingProgress(ctx)
	return out, err
}

func (p *Panel) ratings(w http.ResponseWriter, r *http.Request, s *session) {
	out, err := p.ratingsState(r.Context())
	if err != nil {
		p.Logger.Error("reading the ratings failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// titlesShown are the choices for which titles no library has are shown.
var titlesShown = []string{"all", "released", "home"}

// setRatings changes the ratings country, to one TMDB has scales for, or
// "" to follow the server's region, and which titles no library has are
// shown.
func (p *Panel) setRatings(w http.ResponseWriter, r *http.Request, s *session) {
	var req struct {
		Country string `json:"country"`
		Shown   string `json:"shown"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "not a valid request"})
		return
	}
	ctx := r.Context()
	// Everything checked before anything is saved: a refusal changes nothing.
	// The country only checked when it changes: before TMDB's scales are
	// known (a fresh server, no token yet), the list is empty, and the
	// titles shown could never change.
	current, _, _ := p.Store.ChosenRatingsCountry(ctx)
	countries, err := p.Store.RatingCountries(ctx)
	if err == nil && req.Country != "" && req.Country != current && !slices.Contains(countries, req.Country) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "TMDB has no ratings for this country"})
		return
	}
	if req.Shown != "" && !slices.Contains(titlesShown, req.Shown) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "not a choice for the titles shown"})
		return
	}
	if req.Shown != "" {
		old, err := p.Store.TitlesShown(ctx)
		if err == nil && old != req.Shown {
			if err = p.Store.SetTitlesShown(ctx, req.Shown); err == nil {
				p.Logger.Info("the titles shown changed in the control panel", "shown", req.Shown, "by", s.logID)
			}
		}
		if err != nil {
			p.Logger.Error("changing the titles shown failed", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
			return
		}
	}
	if err == nil {
		err = p.Store.SetRatingsCountry(ctx, req.Country)
	}
	out, err2 := p.ratingsState(ctx)
	if err == nil {
		err = err2
	}
	if err != nil {
		p.Logger.Error("changing the ratings country failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
		return
	}
	p.accessChanged()
	p.Logger.Info("ratings country changed in the control panel", "country", req.Country, "by", s.logID)
	writeJSON(w, http.StatusOK, out)
}

// homeJSON is what the site's home page shows besides the libraries.
type homeJSON struct {
	// MissingTitles is whether titles no library has show there too, among
	// what's trending and in the slideshow, to be requested.
	MissingTitles bool `json:"missingTitles"`
}

func (p *Panel) home(w http.ResponseWriter, r *http.Request, s *session) {
	on, err := p.Store.HomeMissing(r.Context())
	if err != nil {
		p.Logger.Error("reading the home page's settings failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
		return
	}
	writeJSON(w, http.StatusOK, homeJSON{MissingTitles: on})
}

func (p *Panel) setHome(w http.ResponseWriter, r *http.Request, s *session) {
	var req homeJSON
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "not a valid request"})
		return
	}
	ctx := r.Context()
	old, err := p.Store.HomeMissing(ctx)
	if err == nil && old != req.MissingTitles {
		if err = p.Store.SetHomeMissing(ctx, req.MissingTitles); err == nil {
			p.Logger.Info("titles no library has on the home page changed in the control panel", "on", req.MissingTitles, "by", s.logID)
		}
	}
	if err != nil {
		p.Logger.Error("changing the home page's titles failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
		return
	}
	writeJSON(w, http.StatusOK, req)
}

// titlePagesJSON is how titles' pages show on the site.
type titlePagesJSON struct {
	// Availability is whether a film's or an episode's page says where
	// it's available: this server, and the paired servers holding it.
	Availability bool `json:"availability"`
}

func (p *Panel) titlePages(w http.ResponseWriter, r *http.Request, s *session) {
	on, err := p.Store.TitleAvailability(r.Context())
	if err != nil {
		p.Logger.Error("reading the title pages' settings failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
		return
	}
	writeJSON(w, http.StatusOK, titlePagesJSON{Availability: on})
}

func (p *Panel) setTitlePages(w http.ResponseWriter, r *http.Request, s *session) {
	var req titlePagesJSON
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "not a valid request"})
		return
	}
	ctx := r.Context()
	old, err := p.Store.TitleAvailability(ctx)
	if err == nil && old != req.Availability {
		if err = p.Store.SetTitleAvailability(ctx, req.Availability); err == nil {
			p.Logger.Info("where titles are available on their pages changed in the control panel", "on", req.Availability, "by", s.logID)
		}
	}
	if err != nil {
		p.Logger.Error("changing the title pages' settings failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"type": "internal", "detail": "Overfin's log says why"})
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (p *Panel) setJellyfin(w http.ResponseWriter, r *http.Request, s *session) {
	if p.Jellyfin == nil {
		http.NotFound(w, r)
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": "not a valid request"})
		return
	}
	summary, err := p.Jellyfin.SetJellyfin(r.Context(), req.URL)
	if err != nil {
		// What's wrong, in plain words: it carries no secrets, and only
		// admins see it.
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": err.Error()})
		return
	}
	url, _ := p.Jellyfin.Jellyfin()
	writeJSON(w, http.StatusOK, map[string]string{"summary": summary, "url": url})
}

// setJellyfinAccess opens or closes access to Jellyfin itself. The new
// password goes to the admin who opened it, once.
func (p *Panel) setJellyfinAccess(w http.ResponseWriter, r *http.Request, s *session) {
	if p.Jellyfin == nil {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Open bool `json:"open"`
	}
	if !decode(w, r, &req) {
		return
	}
	name, password, err := p.Jellyfin.SetJellyfinAccess(r.Context(), req.Open)
	if err != nil {
		p.upstreamProblem(w, err, "changing Jellyfin's access")
		return
	}
	if req.Open {
		p.Logger.Warn("access to Jellyfin itself was opened in the control panel", "by", s.logID)
		writeJSON(w, http.StatusOK, map[string]string{"username": name, "password": password})
		return
	}
	p.Logger.Info("access to Jellyfin itself was closed in the control panel", "by", s.logID)
	w.WriteHeader(http.StatusNoContent)
}

// introSkipper says whether Intro Skipper is on Overfin's Jellyfin, and
// where an install stands.
func (p *Panel) introSkipper(w http.ResponseWriter, r *http.Request, s *session) {
	if p.IntroSkipper == nil {
		http.NotFound(w, r)
		return
	}
	// While an install or a removal runs, Jellyfin restarts: the progress
	// says enough.
	progress := p.IntroSkipper.Progress()
	st := progress.Status
	if !progress.Running {
		var err error
		if st, err = p.IntroSkipper.Look(r.Context()); err != nil {
			p.upstreamProblem(w, err, "looking for Intro Skipper")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": st, "progress": progress, "version": introskipper.Version})
}

// installIntroSkipper starts Intro Skipper's install.
func (p *Panel) installIntroSkipper(w http.ResponseWriter, r *http.Request, s *session) {
	if p.IntroSkipper == nil {
		http.NotFound(w, r)
		return
	}
	if err := p.IntroSkipper.Start(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": err.Error()})
		return
	}
	p.Logger.Info("Intro Skipper's install started in the control panel", "by", s.logID)
	writeJSON(w, http.StatusAccepted, p.IntroSkipper.Progress())
}

// removeIntroSkipper starts removing Intro Skipper.
func (p *Panel) removeIntroSkipper(w http.ResponseWriter, r *http.Request, s *session) {
	if p.IntroSkipper == nil {
		http.NotFound(w, r)
		return
	}
	if err := p.IntroSkipper.StartRemoving(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"type": "invalid-request", "detail": err.Error()})
		return
	}
	p.Logger.Info("Intro Skipper's removal started in the control panel", "by", s.logID)
	writeJSON(w, http.StatusAccepted, p.IntroSkipper.Progress())
}

// setTMDBToken sets or removes the operator's TMDB token.
func (p *Panel) setTMDBToken(w http.ResponseWriter, r *http.Request, s *session) {
	if p.TMDBTokens == nil {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	summary, err := p.TMDBTokens.SetTMDBToken(r.Context(), req.Token)
	if err != nil {
		p.upstreamProblem(w, err, "setting TMDB's token")
		return
	}
	out, err := p.ratingsState(r.Context())
	if err != nil {
		p.fail(w, "reading TMDB's state", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": summary, "state": out})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ---- Modules' tabs ------------------------------------------------------------

func (p *Panel) tabs() []Tab {
	if p.Modules == nil {
		return nil
	}
	return p.Modules.Tabs()
}

func (p *Panel) moduleTabs(w http.ResponseWriter, r *http.Request, _ *session) {
	type tabJSON struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		HasTab      bool   `json:"hasTab"`
	}
	out := []tabJSON{}
	for _, t := range p.tabs() {
		out = append(out, tabJSON{Name: t.Name, Description: t.Description, HasTab: t.UI != nil})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// moduleFile serves a file of a switched-on module's tab.
func (p *Panel) moduleFile(w http.ResponseWriter, r *http.Request, _ *session) {
	for _, t := range p.tabs() {
		if t.Name == r.PathValue("name") && t.UI != nil {
			http.StripPrefix("/admin/modules/"+t.Name+"/", http.FileServerFS(noListing{t.UI})).ServeHTTP(w, r)
			return
		}
	}
	http.NotFound(w, r)
}
