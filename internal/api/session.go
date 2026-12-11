package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/overfin/server/internal/cookie"
	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/lang"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/provision"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/store"
)

// CookieName is Overfin's session cookie, by its base name: over HTTPS,
// package cookie gives it the __Host- prefix, so browsers require Secure,
// Path=/ and no Domain, and no other subdomain can set it (SECURITY.md rule
// 26).
const CookieName = "overfin"

// Sessions ties each browser or device to an account, its active profile and
// its own session. The identity provider says who the visitor is; the
// session remembers which profile this device is using.
type Sessions struct {
	// Offers is what the server offers beyond the library, for /me.
	Offers Offers
	// Demo is demo mode (site.demo): see InDemo.
	Demo        bool
	Provisioner *provision.Provisioner
	Store       *store.Store
	Logger      *slog.Logger
	// Lifetime of a session without activity; it slides with use.
	Lifetime time.Duration
	// SetupOffers are the other ways features offer to set an account up
	// than a new one, as account-setup-required carries them. While there
	// are any, a first visit asks instead of creating an account.
	SetupOffers map[string]string
	// StepUpURL is where a fresh login is confirmed, and FreshFor how long
	// it counts; without one, actions that need a fresh login are refused.
	StepUpURL string
	FreshFor  time.Duration
	// SignIn is Overfin's own sign-in; nil only in tests that give the
	// identity themselves.
	SignIn SignIn
}

// SignIn is Overfin's own sign-in: through an identity provider (Auth) or
// by itself (Managed).
type SignIn interface {
	routes.Set
	// Middleware sets the identity from the login cookie.
	Middleware(next http.Handler) http.Handler
	// Admit lets a request for the site's pages through when the visitor
	// is signed in and allowed; otherwise it answers itself (a page visit
	// goes to the sign-in) and reports false.
	Admit(w http.ResponseWriter, r *http.Request) bool
	// Logout ends this browser's login. It returns where to go to also
	// leave the identity provider, if anywhere.
	Logout(w http.ResponseWriter, r *http.Request) string
}

// RequireFresh lets an action through only if the session confirmed a login
// recently (rule 31). Otherwise it writes step-up-required, with where to
// confirm one, and returns false.
func (s *Sessions) RequireFresh(w http.ResponseWriter, c *Caller) bool {
	if s.StepUpURL != "" && !c.Session.FreshLogin.IsZero() && time.Since(c.Session.FreshLogin) < s.FreshFor {
		return true
	}
	p := problem.New(problem.StepUpRequired, "")
	p.StepUp = "login"
	if s.StepUpURL != "" {
		p.StepUpURL = s.StepUpURL
	} else {
		p.Detail = "this server offers no way to confirm a login, so this can't be done here"
	}
	problem.Write(w, p)
	return false
}

// InDemo refuses, in demo mode, what would change the demo for the
// visitors who share its accounts: a password, an account deleted,
// profiles and their PINs, the account's language, other devices signed
// out. It writes demo-mode and returns true then.
func (s *Sessions) InDemo(w http.ResponseWriter) bool {
	if !s.Demo {
		return false
	}
	problem.Send(w, problem.DemoMode, "")
	return true
}

// Caller is who is making a request: account, session, active profile.
// Profile is nil while the session has none chosen (see CurrentAccount).
type Caller struct {
	Account *store.Account
	Session *store.Session
	Profile *store.Profile
	Owner   *store.Profile
}

// IsOwner reports whether the active profile is the account's owner.
func (c *Caller) IsOwner() bool { return c.Profile != nil && c.Profile.ID == c.Owner.ID }

// touchEvery limits how often a session's activity is written.
const touchEvery = time.Minute

// Current resolves the caller, starting a session if needed. It writes the
// problem and returns nil when there is no usable account, or no profile
// chosen yet.
func (s *Sessions) Current(w http.ResponseWriter, r *http.Request) *Caller {
	c := s.CurrentAccount(w, r)
	if c != nil && c.Profile == nil {
		problem.Send(w, problem.ProfileRequired, "")
		return nil
	}
	if c != nil {
		// Titles read for it come in its account's language.
		c.Profile.TextLanguage, _ = s.Store.LanguageOf(r.Context(), c.Account)
	}
	return c
}

// CurrentAccount is Current for the few routes that work before a profile
// is chosen: the account, the profile list, switching profile, step-up.
//
// A session starts on the owner profile, unless the owner protected it with
// a PIN: then it starts with none, and so does a session whose profile was
// deleted. Falling back to the owner profile would skip its PIN.
//
// A login in kids mode (store.Login.Kids, SECURITY.md rule 31) starts its
// sessions on its kids profile, and never falls back to the owner profile:
// a session of it on any other profile, or whose kids profile was deleted,
// has none, until a kids profile is chosen or a fresh login leaves.
func (s *Sessions) CurrentAccount(w http.ResponseWriter, r *http.Request) *Caller {
	id, _ := identity.FromContext(r.Context())
	ctx := r.Context()
	acct, owner, err := s.Provisioner.Find(ctx, id)
	switch {
	case err == nil:
	case errors.Is(err, provision.ErrNoAccount):
		s.setupRequired(w, r)
		return nil
	case errors.Is(err, provision.ErrNotAllowed):
		problem.Send(w, problem.AccountNotAllowed, "")
		return nil
	case errors.Is(err, provision.ErrExpired):
		problem.Send(w, problem.AccountExpired, "")
		return nil
	case errors.Is(err, context.Canceled):
		return nil // the client left: nobody to answer, nothing wrong
	default:
		s.Logger.Error("account lookup failed", "err", err)
		problem.Send(w, problem.Internal, "")
		return nil
	}

	// A session only counts for the account it was created for: a cookie
	// carried to another person's browser is simply ignored there.
	//
	// In a batch, its requests find and make the session one at a time:
	// the first finding none makes it, the others take it up (a session
	// each would stay listed for a month).
	release := cookie.Hold(r)
	sess, ok := s.session(w, r, acct, owner)
	release()
	if !ok {
		return nil
	}

	var prof *store.Profile
	switch {
	case sess.ActiveProfileID == owner.ID:
		prof = owner
	case sess.ActiveProfileID != "":
		if p, err := s.Store.Profile(ctx, acct.ID, sess.ActiveProfileID); err == nil {
			prof = p
		}
	}
	if sess.LoginKids && prof != nil && prof.Kind != "kids" && prof.ID != sess.KidsProfileID {
		prof = nil // kids mode is left only through a fresh login (rule 31)
	}
	if prof == nil && !owner.HasPIN && !sess.LoginKids {
		prof = owner // nothing to protect: the owner profile is the default
	}
	return &Caller{Account: acct, Session: sess, Profile: prof, Owner: owner}
}

// session is the caller's session, found by its cookie or made now; false
// once it has answered.
func (s *Sessions) session(w http.ResponseWriter, r *http.Request, acct *store.Account, owner *store.Profile) (*store.Session, bool) {
	ctx := r.Context()
	var sess *store.Session
	var token string
	if c, err := cookie.Get(r, CookieName); err == nil && len(c.Value) <= 64 {
		if found, err := s.Store.SessionByToken(ctx, c.Value); err == nil && found.AccountID == acct.ID {
			sess, token = found, c.Value
		}
	}
	if sess == nil {
		// The login first: in kids mode, the session starts there. A
		// login cookie that can't be read now fails closed.
		var login *store.Login
		if c, err := cookie.Get(r, LoginCookie); err == nil && len(c.Value) <= 64 {
			l, err := s.Store.LoginByToken(ctx, c.Value)
			switch {
			case err == nil:
				login = l
			case errors.Is(err, store.ErrNotFound):
			case errors.Is(err, context.Canceled):
				return nil, false
			default:
				s.Logger.Error("could not read a login", "err", err)
				problem.Send(w, problem.Internal, "")
				return nil, false
			}
		}
		start := owner.ID
		if owner.HasPIN {
			start = ""
		}
		if login != nil && login.Kids {
			start = login.KidsProfileID
		}
		created, token, err := s.Store.CreateSession(ctx, acct.ID, start, deviceName(r.UserAgent()), s.Lifetime)
		if errors.Is(err, context.Canceled) {
			return nil, false // the client left: nobody to answer, nothing wrong
		}
		if err != nil {
			s.Logger.Error("could not create a session", "err", err)
			problem.Send(w, problem.Internal, "")
			return nil, false
		}
		sess = created
		s.setCookie(w, r, token)
		if login != nil {
			if err := s.Store.SetSessionLogin(ctx, sess.ID, login.ID); err != nil {
				s.Logger.Warn("could not note a session's login", "err", err)
			}
			sess.LoginID, sess.LoginKids, sess.KidsProfileID = login.ID, login.Kids, login.KidsProfileID
		}
	} else if time.Since(sess.LastActive) > touchEvery {
		// The cookie slides with it: else the browser drops it Lifetime
		// after it was made, however much it's used.
		if s.Store.TouchSession(ctx, sess.ID, s.Lifetime) == nil {
			s.setCookie(w, r, token)
		}
		s.noteLogin(r, sess) // sessions older than this know their login so
	}

	return sess, true
}

// noteLogin keeps which login a session came from, so that ending it ends
// the login too (Store.DeleteSession), and gives sess its login's kids mode.
func (s *Sessions) noteLogin(r *http.Request, sess *store.Session) {
	c, err := cookie.Get(r, LoginCookie)
	if err != nil || len(c.Value) > 64 {
		return
	}
	if l, err := s.Store.LoginByToken(r.Context(), c.Value); err == nil {
		if err := s.Store.SetSessionLogin(r.Context(), sess.ID, l.ID); err != nil {
			s.Logger.Warn("could not note a session's login", "err", err)
		}
		sess.LoginID, sess.LoginKids, sess.KidsProfileID = l.ID, l.Kids, l.KidsProfileID
	}
}

// setupRequired answers that there's no account yet, with the other ways
// features offer to set one up.
func (s *Sessions) setupRequired(w http.ResponseWriter, r *http.Request) {
	p := problem.New(problem.AccountSetupRequired, "")
	p.Offers = s.SetupOffers
	if offered, def, _, err := s.Store.Languages(r.Context()); err == nil {
		p.Language = pickLanguage(r.Header.Get("Accept-Language"), offered, def)
		p.Languages = append(p.Languages, lang.Named(offered)...)
	}
	problem.Write(w, p)
}

func (s *Sessions) setCookie(w http.ResponseWriter, r *http.Request, token string) {
	cookie.Set(w, r, &http.Cookie{Name: CookieName, Value: token, MaxAge: int(s.Lifetime.Seconds())})
}

func clearCookie(w http.ResponseWriter, r *http.Request) { cookie.Clear(w, r, CookieName) }

// deviceName summarizes a User-Agent as "Browser · System", with no word
// of any language. Only this summary is stored, never the User-Agent
// itself (rule 58).
func deviceName(ua string) string {
	browser := ""
	switch {
	case strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "OPR/"):
		browser = "Opera"
	case strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	system := ""
	switch {
	case strings.Contains(ua, "Android"):
		system = "Android"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		system = "iOS"
	case strings.Contains(ua, "Windows"):
		system = "Windows"
	case strings.Contains(ua, "Mac OS X"):
		system = "macOS"
	case strings.Contains(ua, "CrOS"):
		system = "ChromeOS"
	case strings.Contains(ua, "Linux"):
		system = "Linux"
	}
	switch {
	case browser != "" && system != "":
		return browser + " · " + system
	case browser != "":
		return browser
	case system != "":
		return system
	}
	return "Unknown device"
}
