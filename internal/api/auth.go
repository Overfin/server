package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"hash/fnv"
	"html"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/overfin/server/internal/cookie"
	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/provision"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/store"
)

const (
	loginPath    = "/api/v1/login"
	gatePath     = "/api/v1/gate"
	StepUpPath   = "/api/v1/step-up"
	callbackPath = "/api/v1/auth/callback"
	finishPath   = "/api/v1/auth/finish"

	// LoginCookie holds a login made through Overfin (identity modes
	// "oidc" and "managed"); pendingCookie ties a login in progress to the
	// browser that started it. Both are base names (package cookie).
	LoginCookie   = "overfin-login"
	pendingCookie = "overfin-auth"
)

// Auth talks to the identity provider over OpenID Connect, in identity mode
// "oidc": it logs users in, re-checks their logins with the provider,
// offers step-up (confirming a fresh login before destructive actions,
// SECURITY.md rule 31), and serves the gate a reverse proxy consults before
// serving the site's pages.
//
// The provider returns the browser to /auth/callback, which only bounces it,
// by a same-origin navigation, to /auth/finish: that hop makes the browser
// send its cookies even when the provider lives on another site.
type Auth struct {
	Sessions    *Sessions
	Store       *store.Store
	Provisioner *provision.Provisioner
	Provider    *oidc.Provider
	// FreshFor is how long a confirmed login counts as fresh for step-up.
	FreshFor time.Duration
	// LoginLifetime is how long a login lasts without activity.
	LoginLifetime time.Duration
	// Recheck is how often a login is confirmed again with the provider; a
	// user disabled there is out within this time.
	Recheck time.Duration
	// NeedGroups asks the provider for the user's groups, for a required
	// group.
	NeedGroups bool
	// AdminGroup, when set, is the control panel's group: logins also ask
	// for groups, and keep this one only (unless NeedGroups keeps them all),
	// so the site knows its admins.
	AdminGroup string
	Logger     *slog.Logger

	mu      sync.Mutex
	pending map[string]pendingAuth // by state
	locks   [64]ctxLock            // re-checks, striped by login ID
	// failed are the logins whose last re-check failed with the provider
	// out of reach, by ID, with when: the requests waiting behind it
	// don't each try again (each up to the client's timeout, in turn).
	failed sync.Map
}

// recheckRetry is how long a re-check that failed (the provider out of
// reach) isn't tried again for that login: within the outage grace it's
// accepted meanwhile, past it refused.
const recheckRetry = time.Minute

// refreshFor bounds a re-check's refresh, which runs on after its request
// ends (the provider's client has its own 15 s limit).
const refreshFor = 20 * time.Second

// pendingAuth is one login or step-up waiting for the provider's answer.
type pendingAuth struct {
	StepUp bool
	// Binding ties the answer to where it started: the session for a
	// step-up, the pending cookie for a login.
	Binding   string
	AccountID string
	Nonce     string
	Verifier  string
	Return    string
	Started   time.Time
	// From is who started it (clientFrom): one client can't push everyone
	// else's out.
	From string
}

const (
	// pendingFor is how long a user has to complete a login.
	pendingFor = 10 * time.Minute
	// maxPending caps waiting logins and step-ups; the oldest of the
	// client holding the most go first.
	maxPending = 10_000
	// maxPendingFrom caps those of one client; its own oldest go first.
	maxPendingFrom = 20
	// shortLogin is how long a login lasts when the provider gives no
	// refresh token to re-check it with. It doesn't slide with activity.
	shortLogin = 12 * time.Hour
	// outageGrace keeps logins working while the provider is unreachable,
	// counted from the last successful check. After that, they fail closed.
	outageGrace = time.Hour
)

func (*Auth) Name() string { return "auth" }

func (a *Auth) Register(r *routes.Registrar) error {
	if err := r.HandleFunc("GET "+StepUpPath, a.startStepUp); err != nil {
		return err
	}
	if err := r.HandleNavigation("GET "+callbackPath, http.HandlerFunc(a.callback)); err != nil {
		return err
	}
	if err := r.HandlePublic("GET "+finishPath, http.HandlerFunc(a.finish)); err != nil {
		return err
	}
	// Login is reached from the gate's redirect, so possibly from another
	// site; it starts a login for this browser and nothing else.
	if err := r.HandleNavigation("GET "+loginPath, http.HandlerFunc(a.startLogin)); err != nil {
		return err
	}
	return r.HandleCrossSite("GET "+gatePath, http.HandlerFunc(a.gate))
}

// ---- Logins -------------------------------------------------------------------------

// Middleware sets the identity from the login cookie (identity mode
// "oidc"). Identity headers play no part.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := cookie.Get(r, LoginCookie); err == nil && len(c.Value) <= 64 {
			if l, slid := a.current(r.Context(), c.Value); l != nil {
				if slid {
					// The cookie slides with the login: else the browser drops
					// it LoginLifetime after the sign-in however it's used.
					cookie.Set(w, r, &http.Cookie{Name: LoginCookie, Value: c.Value, MaxAge: int(a.LoginLifetime.Seconds())})
				}
				r = r.WithContext(identity.With(r.Context(), identity.Identity{Subject: l.Subject, Groups: l.Groups}))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ctxLock is a lock waited for within a context.
type ctxLock struct {
	once sync.Once
	ch   chan struct{}
}

// lock takes it, or says false when ctx ends first.
func (l *ctxLock) lock(ctx context.Context) bool {
	l.once.Do(func() { l.ch = make(chan struct{}, 1) })
	select {
	case l.ch <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (l *ctxLock) unlock() { <-l.ch }

// current returns the login for a cookie value, confirming it again with
// the provider when the last check is older than Recheck, and whether its
// lifetime slid (confirmed again now). It returns nil when there is no
// valid login.
func (a *Auth) current(ctx context.Context, token string) (*store.Login, bool) {
	l, err := a.Store.LoginByToken(ctx, token)
	if err != nil {
		return nil, false
	}
	if l.RefreshToken == "" || time.Since(l.Checked) < a.Recheck {
		return l, false // nothing to re-check with, or checked recently
	}
	// One re-check at a time per login: a page of posters mustn't send
	// twenty refreshes, and a rotated refresh token can only be used once.
	h := fnv.New32a()
	h.Write([]byte(l.ID))
	lock := &a.locks[h.Sum32()%uint32(len(a.locks))]
	// Waited for within the request: one whose browser gave up leaves.
	if !lock.lock(ctx) {
		return nil, false
	}
	defer lock.unlock()
	if l, err = a.Store.LoginByID(ctx, l.ID); err != nil {
		return nil, false
	}
	if time.Since(l.Checked) < a.Recheck {
		return l, false // someone else just did it
	}
	if at, ok := a.failed.Load(l.ID); ok && time.Since(at.(time.Time)) < recheckRetry {
		// Someone else just tried, the provider out of reach: not again
		// at every request (each would wait for it, one at a time).
		if time.Since(l.Checked) < outageGrace {
			return l, false
		}
		return nil, false
	}
	a.failed.Delete(l.ID)
	// To its end even if the visitor leaves (a poster scrolled away): a
	// provider that rotates refresh tokens has spent the old one, and the
	// new one must be read and kept, or the next check ends the login.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshFor)
	defer cancel()
	got, err := a.Provider.Refresh(ctx, l.RefreshToken, l.Subject)
	switch {
	case errors.Is(err, oidc.ErrRevoked):
		_ = a.Store.DeleteLogin(ctx, l.ID)
		return nil, false
	case errors.Is(err, oidc.ErrUnverified):
		// The provider answered, with something that doesn't check out:
		// no grace (that's for a provider out of reach), refused now.
		a.Logger.Error("re-checking a login: the provider's new ID token doesn't check out; refusing it", "err", err)
		return nil, false
	case err != nil:
		// The provider answered with a new refresh token, its keys out of
		// reach: the old token is spent, the new one is kept.
		if got != nil && got.RefreshToken != "" && got.RefreshToken != l.RefreshToken {
			if serr := a.Store.SetLoginRefreshToken(ctx, l.ID, got.RefreshToken); serr != nil {
				a.Logger.Error("keeping a login's new refresh token failed", "err", serr)
			}
		}
		if time.Since(l.Checked) < outageGrace {
			a.Logger.Warn("re-checking a login failed; still accepting it for now", "err", err)
			a.failed.Store(l.ID, time.Now())
			return l, false
		}
		a.Logger.Error("re-checking a login failed for too long; refusing it", "err", err)
		a.failed.Store(l.ID, time.Now())
		return nil, false
	}
	if a.asksGroups() && got.Groups == nil {
		// Still a valid login, but its groups can't be confirmed: it stops
		// sliding, so groups nobody confirms don't last.
		a.Logger.Warn("the identity provider re-checked a login without an ID token, so its groups can't be " +
			"confirmed and it ends within 12 hours")
		if err := a.Store.LoginCheckedUnconfirmed(ctx, l.ID, got.RefreshToken, min(shortLogin, a.LoginLifetime)); err != nil {
			a.Logger.Error("saving a login check failed", "err", err)
			return nil, false
		}
		return l, false // shortened, not slid
	}
	if a.asksGroups() {
		l.Groups = a.keptGroups(got.Groups)
	}
	if err := a.Store.LoginChecked(ctx, l.ID, l.Groups, got.RefreshToken, a.LoginLifetime); err != nil {
		a.Logger.Error("saving a login check failed", "err", err)
		return nil, false
	}
	return l, true
}

// gate tells a reverse proxy whether to serve a page of the site: yes to
// anyone logged in and allowed, a redirect to the login for a page
// visited by someone who isn't, and no to anything else.
func (a *Auth) gate(w http.ResponseWriter, r *http.Request) {
	if a.admit(w, r, r.Header.Get("X-Forwarded-Uri")) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// Admit lets a request for the site's pages through when the visitor is
// logged in and allowed. Otherwise it answers itself, sending a page visit
// to the login and back, and reports false.
func (a *Auth) Admit(w http.ResponseWriter, r *http.Request) bool {
	return a.admit(w, r, r.URL.RequestURI())
}

func (a *Auth) admit(w http.ResponseWriter, r *http.Request, ret string) bool {
	return admit(w, r, a.Provisioner, ret, loginPath)
}

// SiteGate is who may get the site's pages: with Overfin's own sign-in,
// the signed-in and allowed (SignIn.Admit); without one (only in tests that
// give the identity themselves) whoever has an identity, if allowed.
func SiteGate(in SignIn, prov *provision.Provisioner) func(http.ResponseWriter, *http.Request) bool {
	if in != nil {
		return in.Admit
	}
	return func(w http.ResponseWriter, r *http.Request) bool {
		id, ok := identity.FromContext(r.Context())
		switch {
		case !ok:
			problem.Send(w, problem.NotAuthenticated, "")
			return false
		case prov.Allowed(id) != nil:
			problem.Send(w, problem.AccountNotAllowed, "")
			return false
		}
		return true
	}
}

func (a *Auth) startLogin(w http.ResponseWriter, r *http.Request) {
	ret := safeReturn(r.URL.Query().Get("return"))
	if _, ok := identity.FromContext(r.Context()); ok {
		http.Redirect(w, r, ret, http.StatusSeeOther) // already logged in
		return
	}
	binding := oidc.Random(32)
	scope := []string{"offline_access"}
	if a.asksGroups() {
		// Groups come with "profile" (Authentik) or "groups" (Pocket ID);
		// providers ignore the scopes they don't know.
		scope = append(scope, "profile", "groups")
	}
	target, ok := a.begin(w, r, pendingAuth{Binding: binding, Return: ret}, false, scope...)
	if !ok {
		return
	}
	cookie.Set(w, r, &http.Cookie{Name: pendingCookie, Value: binding, MaxAge: int(pendingFor.Seconds())})
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// Logout ends this browser's login, if any, and returns the provider's
// end-session address.
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) string {
	if c, err := cookie.Get(r, LoginCookie); err == nil && len(c.Value) <= 64 {
		if l, err := a.Store.LoginByToken(r.Context(), c.Value); err == nil {
			_ = a.Store.DeleteLogin(r.Context(), l.ID)
		}
	}
	cookie.Clear(w, r, LoginCookie)
	return a.Provider.LogoutURL(r.Context())
}

// ---- Step-up ------------------------------------------------------------------------

func (a *Auth) startStepUp(w http.ResponseWriter, r *http.Request) {
	c := a.Sessions.CurrentAccount(w, r)
	if c == nil {
		return
	}
	target, ok := a.begin(w, r, pendingAuth{StepUp: true, Binding: c.Session.ID, AccountID: c.Account.ID,
		Return: safeReturn(r.URL.Query().Get("return"))}, true)
	if ok {
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}

// ---- Shared -------------------------------------------------------------------------

// safeReturn accepts only a path on this site: no scheme, no other host, no
// "//" or backslash tricks, no control characters.
func safeReturn(s string) string {
	if s == "" || len(s) > 512 || s[0] != '/' || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\") {
		return "/"
	}
	for _, c := range s {
		if c < 0x21 || c == 0x7f {
			return "/"
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return s
}

// begin records a pending login or step-up and returns where to send the
// browser. It writes the problem and returns false on failure.
func (a *Auth) begin(w http.ResponseWriter, r *http.Request, p pendingAuth, fresh bool, scope ...string) (string, bool) {
	p.Nonce, p.Verifier, p.Started = oidc.Random(32), oidc.Random(32), time.Now()
	p.From = clientFrom(identity.ClientIP(r.Context()))
	state := oidc.Random(32)
	target, err := a.Provider.AuthURL(r.Context(), state, p.Nonce, p.Verifier, fresh, scope...)
	if err != nil {
		a.Logger.Error("identity provider unavailable", "err", err)
		problem.Send(w, problem.ServerBusy, "")
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		a.pending = map[string]pendingAuth{}
	}
	for k, v := range a.pending {
		if p.Started.Sub(v.Started) > pendingFor {
			delete(a.pending, k)
		}
	}
	a.makeRoom(p.From)
	a.pending[state] = p
	return target, true
}

// evictOldest drops the oldest pending login among those that match, when
// there are max of them already. Callers hold mu.
func (a *Auth) evictOldest(match func(pendingAuth) bool, max int) {
	var oldest string
	n := 0
	for k, v := range a.pending {
		if !match(v) {
			continue
		}
		n++
		if oldest == "" || v.Started.Before(a.pending[oldest].Started) {
			oldest = k
		}
	}
	if n >= max {
		delete(a.pending, oldest)
	}
}

// makeRoom makes room for a pending login from a client. Too many: the
// client's own oldest go first; then, all clients' together, the oldest
// of the one holding the most. Someone keeping the map full from many
// addresses evicts their own, not people's logins in progress. Callers
// hold mu.
func (a *Auth) makeRoom(from string) {
	a.evictOldest(func(v pendingAuth) bool { return v.From == from }, maxPendingFrom)
	if len(a.pending) >= maxPending {
		fullest := a.fullest()
		a.evictOldest(func(v pendingAuth) bool { return v.From == fullest }, 1)
	}
}

// fullest is the client holding the most pending logins. Callers hold mu.
func (a *Auth) fullest() string {
	count := map[string]int{}
	most, from := 0, ""
	for _, v := range a.pending {
		count[v.From]++
		if n := count[v.From]; n > most {
			most, from = n, v.From
		}
	}
	return from
}

// clientFrom names a client for limits: its address, or for IPv6 its /64,
// which one connection usually gets whole.
func clientFrom(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	if ip.Is6() && !ip.Is4In6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.Unmap().String()
}

// callback bounces the provider's answer to finish with a same-origin
// navigation. It acts on nothing and needs no cookie.
func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	next := url.Values{}
	for _, k := range []string{"state", "code", "error"} {
		if v := q.Get(k); v != "" && len(v) <= 2048 {
			next.Set(k, v)
		}
	}
	target := html.EscapeString(finishPath + "?" + next.Encode())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=` +
		target + `"><title>Logging in…</title><a href="` + target + `">Continue</a>`))
}

func (a *Auth) finish(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.mu.Lock()
	p, ok := a.pending[q.Get("state")]
	delete(a.pending, q.Get("state")) // single use, whatever happens next
	a.mu.Unlock()
	if !ok || time.Since(p.Started) > pendingFor {
		problem.Send(w, problem.NotFound, "")
		return
	}
	if p.StepUp {
		a.finishStepUp(w, r, p)
	} else {
		a.finishLogin(w, r, p)
	}
}

func (a *Auth) finishLogin(w http.ResponseWriter, r *http.Request, p pendingAuth) {
	// The answer must come back to the browser that started the login:
	// otherwise someone could log a victim into the attacker's account.
	c, err := cookie.Get(r, pendingCookie)
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(p.Binding)) != 1 {
		problem.Send(w, problem.NotFound, "")
		return
	}
	cookie.Clear(w, r, pendingCookie)
	q := r.URL.Query()
	if code, refused := oidc.Refused(q); refused {
		a.Logger.Warn("login refused by the identity provider", "error", code)
		detail := "the identity provider refused the login"
		if code == "access_denied" {
			detail = "the login was cancelled or refused"
		}
		problem.Send(w, problem.NotAuthenticated, detail)
		return
	}
	ctx := r.Context()
	login, err := a.Provider.Exchange(ctx, q.Get("code"), p.Verifier, p.Nonce)
	if err != nil || !identity.ValidSubject(login.Subject) {
		a.Logger.Warn("login not accepted", "err", err)
		problem.Send(w, problem.NotAuthenticated, "the login could not be confirmed")
		return
	}
	lifetime := a.LoginLifetime
	if login.RefreshToken == "" {
		// Without a refresh token the login can't be re-checked, so it
		// gets a short, fixed life instead.
		lifetime = min(shortLogin, a.LoginLifetime)
		a.Logger.Warn("the identity provider gave no refresh token, so logins last 12 hours " +
			"and aren't re-checked; allow refresh tokens (usually the offline_access scope) to fix that")
	}
	var groups []string
	if a.asksGroups() {
		if login.Groups == nil && a.NeedGroups {
			a.Logger.Error("the identity provider sent no groups claim")
		}
		groups = a.keptGroups(login.Groups)
	}
	if a.Provisioner.Allowed(identity.Identity{Subject: login.Subject, Groups: groups}) != nil {
		problem.Send(w, problem.AccountNotAllowed, "")
		return
	}
	_, token, err := a.Store.CreateLogin(ctx, login.Subject, groups, login.RefreshToken, lifetime)
	if err != nil {
		a.Logger.Error("saving a login failed", "err", err)
		problem.Send(w, problem.Internal, "")
		return
	}
	cookie.Set(w, r, &http.Cookie{Name: LoginCookie, Value: token, MaxAge: int(lifetime.Seconds())})
	http.Redirect(w, r, p.Return, http.StatusSeeOther)
}

func (a *Auth) finishStepUp(w http.ResponseWriter, r *http.Request, p pendingAuth) {
	if _, ok := identity.FromContext(r.Context()); !ok {
		problem.Send(w, problem.NotAuthenticated, "")
		return
	}
	c := a.Sessions.CurrentAccount(w, r)
	if c == nil {
		return
	}
	// The state must come from this very session: a step-up started
	// elsewhere can't be completed here, nor the other way round.
	if p.Binding != c.Session.ID || p.AccountID != c.Account.ID {
		problem.Send(w, problem.NotFound, "")
		return
	}
	q := r.URL.Query()
	if code, refused := oidc.Refused(q); refused {
		// Cancelled or refused at the provider: back to the page, still not
		// fresh.
		a.Logger.Warn("step-up refused by the identity provider", "error", code)
		http.Redirect(w, r, p.Return, http.StatusSeeOther)
		return
	}
	login, err := a.Provider.Exchange(r.Context(), q.Get("code"), p.Verifier, p.Nonce)
	if err != nil {
		a.Logger.Warn("step-up: login not accepted", "err", err)
		problem.Send(w, problem.StepUpRequired, "the login could not be confirmed")
		return
	}
	// The same person, and a login made after the step-up started: an
	// older session at the provider doesn't count.
	if login.Subject != c.Account.Subject {
		a.Logger.Warn("step-up: login by another user")
		problem.Send(w, problem.StepUpRequired, "that login is for another user")
		return
	}
	if login.AuthTime.Before(p.Started.Add(-5 * time.Second)) {
		a.Logger.Warn("step-up: the identity provider reported an old login",
			"stepUpStarted", p.Started.UTC().Format(time.RFC3339), "loginTime", login.AuthTime.UTC().Format(time.RFC3339))
		problem.Send(w, problem.StepUpRequired, "the identity provider didn't ask for a new login")
		return
	}
	ctx := r.Context()
	if err := a.Store.SetFreshLogin(ctx, c.Account.ID, c.Session.ID, time.Now()); err != nil {
		problem.Send(w, problem.Internal, "")
		return
	}
	// The account holder is back: PIN locks lift (rule 34).
	if err := a.Store.UnlockPINs(ctx, c.Account.ID); err != nil {
		a.Logger.Error("step-up: unlocking PINs failed", "err", err)
	}
	http.Redirect(w, r, p.Return, http.StatusSeeOther)
}

// asksGroups reports whether logins ask the provider for groups.
func (a *Auth) asksGroups() bool { return a.NeedGroups || a.AdminGroup != "" }

// keptGroups is what a login keeps of the groups the provider sent: all of
// them for a required group, else the admins' group alone, if there.
func (a *Auth) keptGroups(raw []string) []string {
	groups := identity.CleanGroups(raw)
	if a.NeedGroups {
		return groups
	}
	if slices.Contains(groups, a.AdminGroup) {
		return []string{a.AdminGroup}
	}
	return []string{}
}
