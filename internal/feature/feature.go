// Package feature is the internal contract between Overfin's core and some
// of its features (the watchlist, invitations).
//
// The core is the server and its guards, identity, sessions, accounts and
// profiles, and Overfin's titles as a profile sees them. A feature written
// on this contract adds to it through what this package offers, and
// nothing else: routes that act as the calling profile, the titles as that
// profile sees them only, its own tables in its own database, and errors
// in the API's standard form. That keeps each one isolated, so it can't
// reach another feature or the core's data.
//
// Every feature is built in: there's no way to add one of one's own.
package feature

import (
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"net/http"
	"time"
)

// Feature is one feature grafted onto the core: its routes, settings,
// panel tab and database.
type Feature interface {
	// Info describes the feature. The core reads it once, at startup.
	Info() Info
	// Setup registers the feature's routes. It runs at startup and each
	// time the configuration changes, so it must only register, never start
	// work of its own.
	Setup(h Host) error
}

// Info describes a feature.
type Info struct {
	// Name names it, e.g. "watchlist": its settings, its database, its
	// tab. Lowercase letters, digits and dashes.
	Name string
	// Description is shown in the control panel.
	Description string
	// AdminUI, when set, is the feature's tab in the control panel: a
	// panel.js whose default export is render(root, panel), called with
	// the tab's element and helpers (panel.api(method, path, body) for the
	// feature's admin routes, panel.h for building elements). It's served
	// on the panel's private listener only, beside any files it needs.
	AdminUI fs.FS
	// Settings are the feature's settings, shown with it in the control
	// panel; Host.Setting reads them.
	Settings []Setting
	// Migrations holds the feature's own SQL migrations, named 001_….sql,
	// 002_….sql and so on, applied in order and only once, to the feature's
	// own database. Tables start with the feature's name. The core's tables
	// aren't there: rows belonging to a profile or an account are deleted
	// with it through Forgetter.
	Migrations fs.FS
}

// Host is what the core offers a feature during Setup.
type Host interface {
	// Handle registers a route that acts as the calling profile. The
	// pattern is "METHOD /api/v1/…" in Go's ServeMux syntax; catch-all
	// patterns are refused. Before h runs, the core has checked the login,
	// found the account and the active profile (PIN, expiry, group…), and
	// answered the caller itself if anything was missing.
	Handle(pattern string, h Handler) error
	// HandleVisitor registers a route for visitors: people signed in at the
	// identity provider who have no account here yet. The pattern is like
	// Handle's. Before h runs, the core has checked the login, that the
	// visitor may have an account (required group…), and that they have
	// none yet.
	HandleVisitor(pattern string, h VisitorHandler) error
	// Handle and HandleVisitor are for Setup only: elsewhere (an offer, an
	// export, a hook) they answer an error.
	//
	// HandleAdmin registers a control panel route, for the feature's tab.
	// The pattern is "METHOD /path"; the core files it under
	// /admin/api/modules/<name>/path, on the panel's private listener, where
	// only signed-in admins reach it.
	HandleAdmin(pattern string, h http.HandlerFunc) error
	// Setting is the current value of one of the feature's settings: the
	// chosen value, "on" or "off" for a switch, or the text.
	Setting(key string) string
	// Templates lists the account templates, Default first.
	Templates(ctx context.Context) ([]AccountTemplate, error)
	// SiteURL is the site's address, e.g. "https://example.org", for links
	// to it; empty when the core doesn't know it.
	SiteURL() string
	// Demo says the server is a demo (site.demo): visitors share its
	// accounts, and nothing they do may last (the core refuses what
	// would; a feature offers nothing that would).
	Demo() bool
	// SignUpLink is the link where people make their account at the
	// identity provider, for an invitation that has uses left (0: no
	// limit) until a time.
	// previous is the ID it returned last time for that invitation (empty
	// the first time): that link is given again while it works, and a new
	// one is made only once it has expired, or is used up while the
	// invitation allows more than it did, so no more people sign up than
	// the invitation allows. The link is empty when the invitation's
	// sign-ups are used up, or when the provider has no such links (people
	// then sign up as it lets them).
	SignUpLink(ctx context.Context, previous string, uses int, until time.Time) (link, id string, err error)
	// DropSignUpLink deletes the link with that ID at the identity
	// provider, its invitation deleted or used up: nobody signs up with it
	// any more. Nothing to do without one.
	DropSignUpLink(ctx context.Context, id string) error
	// DB is the feature's own database: its tables, and nothing else. The
	// core's data is reached through the host, never directly.
	DB() *sql.DB
	// Logger is the feature's logger. Never log tokens, passwords, PINs or
	// what people watch.
	Logger() *slog.Logger
}

// Handler serves one request for the calling profile.
type Handler func(c *Caller, w http.ResponseWriter, r *http.Request)

// Caller is who's making a request: the account and its active profile.
type Caller struct {
	AccountID string
	ProfileID string
	// Kind is the profile's kind: "standard" or "kids".
	Kind string
	// Owner reports whether this is the account's owner profile.
	Owner bool
	// Backend is Overfin's titles, as this profile sees them and only so:
	// the profile's own limits (a kids profile's age, say) apply to
	// everything it returns.
	Backend Backend
	// History brings what the caller did on another Jellyfin server into
	// this profile.
	History History
}

// History is bringing a history from another Jellyfin server into the
// caller's profile, for the migration feature.
type History interface {
	// Copied reports whether the account brought one in already: it may
	// once, until an admin allows it again.
	Copied(ctx context.Context) (bool, error)
	// Copy signs in to the server at from as the caller, with their
	// username and password there, copies their history into this profile
	// (merged with what's here) and signs out; nothing changes on that
	// server, and the password is never kept. It answers the request
	// itself, and reports whether it worked.
	Copy(w http.ResponseWriter, r *http.Request, from, username, password string) bool
}

// Backend is Overfin's titles seen as one profile.
type Backend interface {
	// Title returns one title (in a library or not), or ErrNotFound when it
	// doesn't exist or this profile may not see it.
	Title(ctx context.Context, id string) (Title, error)
	// Titles returns the titles among ids this profile can see, in no
	// particular order; the others are left out.
	Titles(ctx context.Context, ids []string) ([]Title, error)
}

// Forgetter is implemented by a feature that keeps data about profiles or
// accounts: when the core deletes some, it tells every feature that has
// them, and the feature deletes what it holds about
// them (or, for what must stay counted, cuts the link). db is the feature's
// own database. An error is logged and the feature told again by the
// hourly housekeeping until it succeeds, so each must be safe to repeat;
// the deletion itself goes on.
type Forgetter interface {
	ForgetProfiles(ctx context.Context, db *sql.DB, profileIDs []string) error
	ForgetAccount(ctx context.Context, db *sql.DB, accountID string) error
}

// Interested is implemented by a feature that keeps titles people want to
// watch later, so the title valuation counts them. It lists each profile
// and title ID ("title_…"), nothing more; db is the feature's own database.
type Interested interface {
	Interests(ctx context.Context, db *sql.DB) ([]Interest, error)
}

// Interest is a title a profile wants to watch later.
type Interest struct {
	ProfileID string
	TitleID   string
}

// Exporter is implemented by a feature that holds data about a profile, so
// "Download my data" includes it. Export returns something that encodes to
// JSON; it must never include secrets.
type Exporter interface {
	Export(ctx context.Context, h Host, c *Caller) (any, error)
}
