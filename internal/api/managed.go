package api

import (
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/overfin/server/internal/cookie"
	"github.com/overfin/server/internal/creation"
	"github.com/overfin/server/internal/emails"
	"github.com/overfin/server/internal/feature"
	"github.com/overfin/server/internal/identity"
	ofmail "github.com/overfin/server/internal/mail"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/problem"
	"github.com/overfin/server/internal/proof"
	"github.com/overfin/server/internal/provision"
	"github.com/overfin/server/internal/routes"
	"github.com/overfin/server/internal/store"
)

// SigninPath is the sign-in page: the site sends people there.
const SigninPath = signinPagePath

const (
	// ManagedAdminGroup is the group managed sign-in gives admins: the
	// provisioner's admin group in managed mode.
	ManagedAdminGroup = "admins"

	// passwordTries caps wrong passwords for one email from one client
	// address per quarter hour; passwordTriesAll, for one email from
	// anywhere, against guessing from many addresses. The first is the one
	// people meet: someone else's wrong tries never lock them out, unless
	// they come from many addresses.
	passwordTries    = 10
	passwordTriesAll = 100
	// slideEvery is how often a login's lifetime slides with activity.
	slideEvery = 10 * time.Minute
	// verifyFor is how long a link confirming an address works; resetFor,
	// a link to choose a new password.
	verifyFor = 24 * time.Hour
	resetFor  = time.Hour
	// UnconfirmedFor is how long someone who registered has to confirm
	// their address before they're removed.
	UnconfirmedFor = 7 * 24 * time.Hour
	// holdFor is how long a registration holds a use of its invitation:
	// the time to confirm the address, then a day more to set up the
	// account.
	holdFor = UnconfirmedFor + 24*time.Hour
	// keptFor is how long it's held once the address is confirmed, to set
	// up the account (its first sign-in), however late that came.
	keptFor = 30 * 24 * time.Hour
)

// Managed is Overfin's own sign-in (identity mode "managed"): people sign
// in with their email and their password. Accounts come from an admin, or
// from an invitation (/invite/{code}): the person chooses a password, and
// confirms their address by a link sent there before the account works.
// With emails, a forgotten password gets a link to choose another (/reset);
// without, an admin sets a new one.
//
// Whether an email has an account here is never told: registering, asking
// for a link or getting a wrong password answers the same either way.
type Managed struct {
	Sessions    *Sessions
	Store       *store.Store
	Provisioner *provision.Provisioner
	// Mounts are the switched-on modules: the invitations' is asked about
	// a code.
	Mounts []Mount
	// CodeKey hashes the links sent by email (keys.EmailLink).
	CodeKey []byte
	// DeviceKey signs the cookie a browser gets once it signed in
	// (keys.Device); nil, browsers aren't told apart.
	DeviceKey []byte
	// Proof checks the pages' forms against scripts.
	Proof *proof.Checker
	// Mail is the SMTP server; nil (or a nil result) when there's none:
	// then nobody registers, and an admin sets forgotten passwords.
	Mail func() Mailer
	// Emails writes the emails.
	Emails *emails.Writer
	// SiteURL is the site's public address, for links in emails: without
	// it, no email with a link can be sent.
	SiteURL string
	// LoginLifetime is how long a login lasts without activity; FreshFor,
	// how long a confirmed login counts as fresh.
	LoginLifetime time.Duration
	FreshFor      time.Duration
	Logger        *slog.Logger
	// DemoEmail and DemoPassword fill the sign-in page's fields: a public
	// demo's shared account (site.demo_email, site.demo_password, set in
	// demo mode only).
	DemoEmail, DemoPassword string
	// Limits are the sign-in's limits, kept for the whole run: a rebuild
	// (a reload, a setting saved in the panel) makes a new Managed, and
	// mustn't lift them. Nil: its own.
	Limits *SignInLimits

	once     sync.Once
	byIP     *windowLimiter
	byEmail  *windowLimiter
	tries    *windowLimiter
	triesAll *windowLimiter
	// Codes for screens (devicelink.go): new ones per address, screens
	// asking per address, wrong ones per person and per address.
	deviceStarts, deviceChecks    *windowLimiter
	codesBySubject, codesByClient *windowLimiter
	hashing                       chan struct{}
	sendings                      sync.WaitGroup
}

func (*Managed) Name() string { return "signin" }

// SignInLimits are the sign-in's limits (SECURITY.md rules 48, 103):
// password tries, screens' codes, password checks at once.
type SignInLimits struct {
	byIP, byEmail, tries, triesAll, deviceStarts, deviceChecks *windowLimiter
	codesBySubject, codesByClient                              *windowLimiter
	hashing                                                    chan struct{}
}

// NewSignInLimits returns limits with nothing counted yet.
func NewSignInLimits() *SignInLimits {
	return &SignInLimits{
		byIP:     &windowLimiter{max: 20, window: time.Minute},
		byEmail:  &windowLimiter{max: passwordTries, window: 15 * time.Minute},
		tries:    &windowLimiter{max: passwordTries, window: 15 * time.Minute},
		triesAll: &windowLimiter{max: passwordTriesAll, window: 15 * time.Minute},
		// New screen codes per address.
		deviceStarts: &windowLimiter{max: 10, window: 10 * time.Minute},
		// A screen asks every 3 seconds: room for a few at once.
		deviceChecks:   &windowLimiter{max: 60, window: time.Minute},
		codesBySubject: &windowLimiter{max: wrongCodes, window: 15 * time.Minute},
		codesByClient:  &windowLimiter{max: wrongCodes, window: 15 * time.Minute},
		// Password checks are slow on purpose: a few at a time.
		hashing: make(chan struct{}, 2),
	}
}

func (m *Managed) init() {
	m.once.Do(func() {
		l := m.Limits
		if l == nil {
			l = NewSignInLimits()
		}
		m.byIP, m.byEmail, m.tries, m.triesAll = l.byIP, l.byEmail, l.tries, l.triesAll
		m.deviceStarts, m.deviceChecks = l.deviceStarts, l.deviceChecks
		m.codesBySubject, m.codesByClient = l.codesBySubject, l.codesByClient
		m.hashing = l.hashing
	})
}

func (m *Managed) Register(r *routes.Registrar) error {
	m.init()
	// The pages are where emails' links and the site's redirects lead, so
	// possibly from elsewhere; they only show a form.
	if err := r.HandlePage("GET "+signinPagePath, http.HandlerFunc(m.signinPage)); err != nil {
		return err
	}
	if err := r.HandlePage("GET "+resetPagePath, http.HandlerFunc(m.resetPage)); err != nil {
		return err
	}
	if err := r.HandlePage("GET "+linkPagePath, http.HandlerFunc(m.linkPage)); err != nil {
		return err
	}
	if err := r.HandlePage("GET "+setupPagePath, http.HandlerFunc(m.setupPage)); err != nil {
		return err
	}
	for pattern, h := range map[string]http.HandlerFunc{
		"POST /api/v1/signin":          m.signIn,
		"POST /api/v1/signin/password": m.changePassword,
		"POST /api/v1/signin/verify":   m.verify,
		"POST /api/v1/signin/look":     m.verifyLook,
		"POST /api/v1/signin/resend":   m.resend,
		"POST /api/v1/register":        m.register,
		"POST /api/v1/reset":           m.askReset,
		"POST /api/v1/reset/password":  m.reset,
		"POST /api/v1/setup/look":      m.setupLook,
		"POST /api/v1/setup/password":  m.setupPassword,
		"POST /api/v1/device/start":    m.deviceStart,
		"POST /api/v1/device/check":    m.deviceCheck,
	} {
		if err := r.HandlePublic(pattern, h); err != nil {
			return err
		}
	}
	// The apps' login address (the SDK's loginUrl, where an app sends
	// someone whose session ended) is an identity provider's; here, it's
	// the sign-in page.
	if err := r.HandlePublic("GET "+loginPath, http.HandlerFunc(m.login)); err != nil {
		return err
	}
	if err := r.HandleFunc("GET "+StepUpPath, m.stepUp); err != nil {
		return err
	}
	for pattern, h := range map[string]http.HandlerFunc{
		"GET /api/v1/me/signin":       m.signinInfo,
		"PUT /api/v1/me/password":     m.setPassword,
		"POST /api/v1/device/look":    m.deviceLook,
		"POST /api/v1/device/confirm": m.deviceConfirm,
		"GET /api/v1/me/address":      m.addressInfo,
		"POST /api/v1/me/address":     m.confirmAddress,
	} {
		if err := r.HandleFunc(pattern, h); err != nil {
			return err
		}
	}
	return r.HandleCrossSite("GET "+gatePath, http.HandlerFunc(m.gate))
}

// ---- Logins ---------------------------------------------------------------------------

// Middleware sets the identity from the login cookie, for someone who still
// has an account here, isn't disabled, confirmed their address, and has no
// new password to choose first. Someone an admin added is also marked
// admitted: their account needs no invitation of its own. Someone who
// registered needs the invitation they registered with: it's read from
// their record if their account is being set up.
func (m *Managed) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, u := m.currentFor(w, r); u != nil && u.Confirmed && !u.MustChange {
			id := identity.Identity{Subject: u.Subject}
			if u.Admin {
				id.Groups = []string{ManagedAdminGroup}
			}
			ctx := identity.With(r.Context(), id)
			// Removed or disabled since this request found them, by the
			// time their account would be made (the panel's removal runs
			// under the creation lock): no account for no one.
			subject := u.Subject
			ctx = creation.Person(ctx, func(ctx context.Context) error {
				u, err := m.Store.UserBySubject(ctx, subject)
				if errors.Is(err, store.ErrNotFound) || (err == nil && u.Disabled) {
					return provision.ErrNotAllowed
				}
				return err
			})
			if u.Registered {
				ctx = markHeld(ctx, func(ctx context.Context) (string, error) {
					return m.Store.UserInvitation(ctx, subject)
				})
			} else {
				ctx = markAdmitted(ctx)
			}
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

// current returns the signed-in person and their login, sliding its
// lifetime now and then; nils when nobody is.
func (m *Managed) current(r *http.Request) (*store.Login, *store.User) { return m.currentFor(nil, r) }

// currentFor is current, the browser's cookie sliding with the login
// when w is given: else it would end LoginLifetime after the sign-in
// however much it's used (rule 24: after that long without use).
func (m *Managed) currentFor(w http.ResponseWriter, r *http.Request) (*store.Login, *store.User) {
	c, err := cookie.Get(r, LoginCookie)
	if err != nil || len(c.Value) > 64 {
		return nil, nil
	}
	ctx := r.Context()
	l, err := m.Store.LoginByToken(ctx, c.Value)
	if err != nil {
		return nil, nil
	}
	u, err := m.Store.UserBySubject(ctx, l.Subject)
	if err != nil || u.Disabled {
		return nil, nil
	}
	if time.Since(l.Checked) > slideEvery {
		if err := m.Store.LoginChecked(ctx, l.ID, nil, "", m.LoginLifetime); err != nil {
			m.Logger.Error("sliding a login failed", "err", err)
		} else if w != nil {
			cookie.Set(w, r, &http.Cookie{Name: LoginCookie, Value: c.Value, MaxAge: int(m.LoginLifetime.Seconds())})
		}
	}
	return l, u
}

// Admit lets a request for the site's pages through when the visitor is
// signed in and allowed; a page visit by anyone else goes to the sign-in.
func (m *Managed) Admit(w http.ResponseWriter, r *http.Request) bool {
	return admit(w, r, m.Provisioner, r.URL.RequestURI(), signinPagePath)
}

// gate answers a reverse proxy asking whether to serve a page of the site.
func (m *Managed) gate(w http.ResponseWriter, r *http.Request) {
	if admit(w, r, m.Provisioner, r.Header.Get("X-Forwarded-Uri"), signinPagePath) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// Logout ends this browser's login, if any.
func (m *Managed) Logout(w http.ResponseWriter, r *http.Request) string {
	if c, err := cookie.Get(r, LoginCookie); err == nil && len(c.Value) <= 64 {
		if l, err := m.Store.LoginByToken(r.Context(), c.Value); err == nil {
			_ = m.Store.DeleteLogin(r.Context(), l.ID)
		}
	}
	cookie.Clear(w, r, LoginCookie)
	return ""
}

// login sends someone to the sign-in page, coming back where they were.
func (m *Managed) login(w http.ResponseWriter, r *http.Request) {
	q := url.Values{"return": {safeReturn(r.URL.Query().Get("return"))}}
	http.Redirect(w, r, signinPagePath+"?"+q.Encode(), http.StatusSeeOther)
}

// stepUp sends someone signed in to confirm it's them.
func (m *Managed) stepUp(w http.ResponseWriter, r *http.Request) {
	q := url.Values{"fresh": {"1"}, "return": {safeReturn(r.URL.Query().Get("return"))}}
	http.Redirect(w, r, signinPagePath+"?"+q.Encode(), http.StatusSeeOther)
}

// ---- The pages ------------------------------------------------------------------------

// signinPage signs someone in; asks the signed-in person to confirm it's
// them (?fresh=1) or to choose a new password first; or, from an email's
// link, confirms an address (#verify=…, read by the page).
func (m *Managed) signinPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// An email's confirming link needs no login cookie (the link signs in):
	// no trip through the page asking again for it.
	if q.Get("confirm") != "1" && againWithCookie(w, r, m.Store, m.Logger) {
		return
	}
	p := page{Mode: "signin", Return: safeReturn(q.Get("return")), Mail: m.canMail()}
	_, u := m.current(r)
	switch {
	case q.Get("confirm") == "1":
		// An email's link confirming an address: a page of its own, signed
		// in or not (someone signed in, reminded to confirm, opens it too).
		p.Mode = "confirm"
	case u != nil && u.Confirmed && u.MustChange:
		p.Mode = "change"
	case u != nil && u.Confirmed && q.Get("fresh") == "1":
		p.Mode, p.Email = "fresh", u.Email
	case u != nil && u.Confirmed:
		http.Redirect(w, r, p.Return, http.StatusSeeOther) // already signed in
		return
	}
	if p.Mode == "signin" {
		p.DemoEmail, p.DemoPassword = m.DemoEmail, m.DemoPassword
	}
	p.Rules = m.rules(r.Context())
	renderPage(w, r, m.Store, m.Logger, p)
}

// resetPage asks for an email to send a link to; from that link
// (#reset=…, read by the page), it takes a new password. Without emails,
// there's no such page: an admin sets a new password.
func (m *Managed) resetPage(w http.ResponseWriter, r *http.Request) {
	if !m.canMail() {
		http.NotFound(w, r)
		return
	}
	renderPage(w, r, m.Store, m.Logger, page{Mode: "reset", Mail: true, Rules: m.rules(r.Context())})
}

// InvitationPage is the registration form an invitation leads to.
func (m *Managed) InvitationPage(w http.ResponseWriter, r *http.Request, valid bool) {
	renderPage(w, r, m.Store, m.Logger, page{Mode: "invite", Valid: valid, Mail: m.canMail(), Rules: m.rules(r.Context())})
}

// ---- Signing in -----------------------------------------------------------------------

type signinRequest struct {
	Email     string `json:"email"`
	Password  string `json:"password"`
	Link      string `json:"link"`
	Fresh     bool   `json:"fresh"`
	Return    string `json:"return"`
	Challenge string `json:"challenge"`
	Answer    string `json:"answer"`
}

// signIn takes an email and a password; or, to confirm it's them, the
// signed-in person's password alone (that one asks no check against
// scripts: its person is signed in).
func (m *Managed) signIn(w http.ResponseWriter, r *http.Request) {
	req, ok := m.read(w, r)
	if !ok {
		return
	}
	client := clientFrom(identity.ClientIP(r.Context()))
	if req.Fresh {
		login, signedIn := m.current(r)
		if signedIn == nil || !signedIn.Confirmed {
			problem.Send(w, problem.NotAuthenticated, "")
			return
		}
		req.Email = signedIn.Email
		client = confirmingClient(login)
	} else if !m.checked(w, r, req) || !m.cleanEmail(w, r, &req) {
		return
	}
	known := false
	if !req.Fresh {
		// A browser that signed in with this email before: its tries are
		// its own, so guesses from elsewhere never lock it out.
		if id, ok := m.knownDevice(r, req.Email); ok {
			client, known = "device "+id, true
		}
	}
	if !m.mayTry(req.Email, client, time.Now()) {
		m.refuse(w, r, problem.RateLimited, "tooManyTries")
		return
	}
	u, err := m.Store.UserByEmail(r.Context(), req.Email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		m.fail(w, r, err)
		return
	}
	// The same work whether or not there's an account.
	hash := password.Dummy
	if u != nil && u.PasswordHash != "" {
		hash = u.PasswordHash
	}
	select {
	case m.hashing <- struct{}{}:
	case <-r.Context().Done():
		return
	}
	right := password.Check(hash, req.Password)
	<-m.hashing
	if !right || u == nil || u.PasswordHash == "" || u.Disabled {
		m.refuse(w, r, problem.SigninFailed, "wrongPassword")
		return
	}
	// Only wrong passwords count: signing in often isn't trying. The cap
	// for the email from anywhere keeps counting, so the person signing in
	// doesn't clear the way for someone guessing from elsewhere.
	m.tries.forget(triesKey(req.Email, client))
	if !u.Confirmed {
		// Only with the right password: it tells nothing to anyone else.
		writeOK(w, map[string]bool{"unconfirmed": true})
		return
	}
	if req.Fresh {
		m.confirmFresh(w, r, u, req.Return)
		return
	}
	if !known {
		m.rememberDevice(w, r, req.Email)
	}
	m.startLogin(w, r, u, req.Return, true)
}

// confirmingClient is who a signed-in person confirming their password
// counts as (mayTry): this login only, so that someone guessing the
// email's password from elsewhere can't stop its person from confirming,
// nor the other way round. Not a login made through a screen code: a
// stolen login cookie makes as many as it likes, so its tries count
// against the email's cap from anywhere too.
func confirmingClient(l *store.Login) string {
	if l.ByCode {
		return "code login " + l.ID
	}
	return "login " + l.ID
}

// mayTry says whether one more password may be tried for email from client
// (clientFrom's form), counting this try.
func (m *Managed) mayTry(email, client string, now time.Time) bool {
	if !m.tries.allow(triesKey(email, client), now) {
		return false
	}
	if strings.HasPrefix(client, "login ") || strings.HasPrefix(client, "device ") {
		// A signed-in person confirming, or a browser that signed in with
		// this email before: counted by itself alone.
		return true
	}
	return m.triesAll.allow(strings.ToLower(email), now)
}

// deviceCookie is what a browser that signed in keeps, for deviceFor: a
// random ID, signed with the email it signed in with. It names no one
// (the email is only in the signature) and signs no one in; it only lets
// that browser's password tries be counted apart (OWASP's device cookies).
const (
	deviceCookie = "overfin-device"
	deviceFor    = 365 * 24 * time.Hour
)

func (m *Managed) deviceMAC(email, id string) string {
	mac := hmac.New(sha256.New, m.DeviceKey)
	mac.Write([]byte(strings.ToLower(email) + "\n" + id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// knownDevice gives the ID of the browser's device cookie, when it signed
// in with email.
func (m *Managed) knownDevice(r *http.Request, email string) (string, bool) {
	if m.DeviceKey == nil {
		return "", false
	}
	c, err := cookie.Get(r, deviceCookie)
	if err != nil {
		return "", false
	}
	id, sig, ok := strings.Cut(c.Value, ".")
	if !ok || len(id) != 22 || !hmac.Equal([]byte(sig), []byte(m.deviceMAC(email, id))) {
		return "", false
	}
	return id, true
}

// rememberDevice gives the browser a device cookie for email.
func (m *Managed) rememberDevice(w http.ResponseWriter, r *http.Request, email string) {
	if m.DeviceKey == nil {
		return
	}
	b := make([]byte, 16)
	rand.Read(b)
	id := base64.RawURLEncoding.EncodeToString(b)
	cookie.Set(w, r, &http.Cookie{Name: deviceCookie, Value: id + "." + m.deviceMAC(email, id), MaxAge: int(deviceFor.Seconds())})
}

// triesKey is the key of an email's tries from one client address.
func triesKey(email, client string) string { return strings.ToLower(email) + " " + client }

// startLogin signs someone in, here; one with a new password to choose is
// sent to choose it first. The login counts as fresh (rule 31) only when
// a password was just typed: not from an emailed link alone.
func (m *Managed) startLogin(w http.ResponseWriter, r *http.Request, u *store.User, ret string, typed bool) {
	ctx := r.Context()
	l, token, err := m.Store.CreateLogin(ctx, u.Subject, nil, "", m.LoginLifetime)
	if err == nil && typed {
		err = m.Store.SetLoginFresh(ctx, l.ID) // just typed: confirmed
	}
	if err != nil {
		m.fail(w, r, err)
		return
	}
	cookie.Set(w, r, &http.Cookie{Name: LoginCookie, Value: token, MaxAge: int(m.LoginLifetime.Seconds())})
	if u.MustChange {
		ret = signinPagePath + "?" + url.Values{"return": {ret}}.Encode()
	}
	writeOK(w, map[string]string{"next": ret})
}

// confirmFresh marks the signed-in person's login confirmed: it's them.
func (m *Managed) confirmFresh(w http.ResponseWriter, r *http.Request, u *store.User, ret string) {
	ctx := r.Context()
	l, signedIn := m.current(r)
	if signedIn == nil || signedIn.Subject != u.Subject {
		m.refuse(w, r, problem.SigninFailed, "otherPerson")
		return
	}
	if err := m.Store.SetLoginFresh(ctx, l.ID); err != nil {
		m.fail(w, r, err)
		return
	}
	// With an account, its session is confirmed too, and PIN locks lift:
	// the account holder is back (rule 34). An admin may have no account.
	id, _ := identity.FromContext(ctx)
	_, _, err := m.Provisioner.Find(ctx, id)
	switch {
	case errors.Is(err, provision.ErrNoAccount), errors.Is(err, provision.ErrNotAllowed), errors.Is(err, provision.ErrExpired):
		// No account to confirm (an admin's login), or one refused anyway.
	case err != nil:
		// Not "confirmed" when it wasn't: the person would be sent back to
		// be asked again, round and round.
		m.fail(w, r, err)
		return
	default:
		c := m.Sessions.CurrentAccount(w, r)
		if c == nil {
			return
		}
		if err := m.Store.SetFreshLogin(ctx, c.Account.ID, c.Session.ID, time.Now()); err != nil {
			m.fail(w, r, err)
			return
		}
		if err := m.Store.UnlockPINs(ctx, c.Account.ID); err != nil {
			m.Logger.Error("step-up: unlocking PINs failed", "err", err)
		}
	}
	writeOK(w, map[string]string{"next": ret})
}

// changePassword takes the new password of someone signed in who must
// choose one (an admin made their account, or set it for them).
func (m *Managed) changePassword(w http.ResponseWriter, r *http.Request) {
	req, ok := m.read(w, r)
	if !ok {
		return
	}
	l, u := m.current(r)
	if u == nil || !u.Confirmed {
		problem.Send(w, problem.NotAuthenticated, "")
		return
	}
	if !u.MustChange {
		writeOK(w, map[string]string{"next": req.Return})
		return
	}
	if m.Sessions.InDemo(w) {
		return
	}
	hash, ok := m.newPassword(w, r, req.Password)
	if !ok {
		return
	}
	ctx := r.Context()
	// The other logins end with it (rule 109), before the person is let
	// off choosing one: if that fails, they're told so and try again, and
	// the try again does it all (must change still set).
	err := m.Store.SetPassword(ctx, u.Subject, hash)
	if err == nil {
		err = m.Store.DeleteOtherLogins(ctx, u.Subject, l.ID)
	}
	if err == nil {
		err = m.Store.SetMustChange(ctx, u.Subject, false)
	}
	if err != nil {
		m.fail(w, r, err)
		return
	}
	writeOK(w, map[string]string{"next": req.Return})
}

// ---- Registering ----------------------------------------------------------------------

// register makes the account of someone with an invitation (opened in
// this browser): their email alone, then a link to it, where they confirm
// it and choose their password. Nobody chooses the password of an address
// they can't read: someone registering another's address gets nothing.
// The registration takes a use of the invitation at once, so a single-use
// invitation lets one person register. An email that has an
// account here gets a notice instead, and the use stays taken until the
// hold runs out, as for a registration never confirmed: giving it back
// would tell, through the invitation still opening, that the email has
// an account (rule 101). The answer is the same.
func (m *Managed) register(w http.ResponseWriter, r *http.Request) {
	req, ok := m.read(w, r)
	if !ok || !m.checked(w, r, req) || !m.cleanEmail(w, r, &req) {
		return
	}
	if !m.canMail() {
		m.refuse(w, r, problem.InvalidRequest, "noMail")
		return
	}
	if !m.byEmail.allow("register "+strings.ToLower(req.Email), time.Now()) {
		m.refuse(w, r, problem.RateLimited, "tooManyTries")
		return
	}
	code, valid, err := m.invitation(r)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	if !valid {
		m.refuse(w, r, problem.InvitationRequired, "inviteInvalid")
		return
	}
	ctx := r.Context()
	inviter, h := inviterOf(m.Mounts)
	hold, err := inviter.Hold(ctx, h, code, time.Now().Add(holdFor))
	if err != nil {
		m.fail(w, r, err)
		return
	}
	if hold == "" {
		// Used up or expired since the check above.
		m.refuse(w, r, problem.InvitationRequired, "inviteInvalid")
		return
	}
	lang := pageLang(r, m.Store)
	u, err := m.Store.RegisterUser(ctx, req.Email, "", hold)
	if err != nil && !errors.Is(err, store.ErrEmailTaken) {
		if rerr := inviter.Release(ctx, h, hold); rerr != nil {
			m.Logger.Error("giving back an invitation's use failed", "err", rerr)
		}
	}
	switch {
	case errors.Is(err, store.ErrEmailTaken):
		m.send(req.Email, lang, "exists", strings.TrimSuffix(m.SiteURL, "/")+signinPagePath)
	case err != nil:
		m.fail(w, r, err)
		return
	default:
		m.Logger.Info("someone registered with an invitation", "user", m.Provisioner.LogID(u.Subject))
		m.sendLink(u, "verify", verifyFor, lang)
	}
	writeOK(w, map[string]bool{"sent": true})
}

// invitation is the code of the invitation this browser opened, and
// whether it still works.
func (m *Managed) invitation(r *http.Request) (string, bool, error) {
	c, err := cookie.Get(r, feature.InviteCookie)
	if err != nil {
		return "", false, nil
	}
	inviter, h := inviterOf(m.Mounts)
	if inviter == nil {
		return "", false, nil
	}
	ok, _, err := inviter.Invitation(r.Context(), h, c.Value)
	return c.Value, ok, err
}

// verify takes the link confirming an address: the account works then,
// and its person is signed in. Someone who registered chooses their
// password here, with the link: none was chosen before (register). One
// who has a password already (a held setup, a reminder) confirms by the
// link alone, and that login isn't fresh. The invitation they registered
// with stays on their record, to shape the account when they set it up.
func (m *Managed) verify(w http.ResponseWriter, r *http.Request) {
	req, ok := m.read(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	u, ok := m.lookLink(w, r, "verify", req.Link)
	if !ok {
		return
	}
	var hash string
	if u.PasswordHash == "" {
		if !m.followsRules(w, r, req.Password) {
			return
		}
		if hash, ok = m.hashPassword(w, r, req.Password); !ok {
			return
		}
	}
	// Used up once the password is hashed: a request cut short leaves it.
	if u, ok = m.takeLink(w, r, "verify", req.Link); !ok {
		return
	}
	if hash != "" && u.PasswordHash == "" {
		if err := m.Store.SetPassword(ctx, u.Subject, hash); err != nil {
			m.fail(w, r, err)
			return
		}
	}
	if err := m.Store.ConfirmUser(ctx, u.Subject); err != nil {
		m.fail(w, r, err)
		return
	}
	m.keepHold(ctx, u.Subject)
	u.Confirmed = true
	m.startLogin(w, r, u, "/", hash != "")
}

// keepHold keeps a just-confirmed registrant's invitation use held while
// they set up the account, whichever link confirmed the address.
func (m *Managed) keepHold(ctx context.Context, subject string) {
	hold, err := m.Store.UserInvitation(ctx, subject)
	if err != nil || hold == "" {
		return
	}
	if inviter, h := inviterOf(m.Mounts); inviter != nil {
		if err := inviter.Keep(ctx, h, hold, time.Now().Add(keptFor)); err != nil {
			m.Logger.Error("keeping an invitation's use held failed", "err", err)
		}
	}
}

// verifyLook says which address a confirming link is for, and whether
// its person chooses their password with it, without using it up.
func (m *Managed) verifyLook(w http.ResponseWriter, r *http.Request) {
	req, ok := m.read(w, r)
	if !ok {
		return
	}
	if !m.byIP.allow("verify "+clientFrom(identity.ClientIP(r.Context())), time.Now()) {
		m.refuse(w, r, problem.RateLimited, "tooManyTries")
		return
	}
	u, ok := m.lookLink(w, r, "verify", req.Link)
	if !ok {
		return
	}
	writeOK(w, map[string]any{"email": u.Email, "choosePassword": u.PasswordHash == ""})
}

// ReleaseInvitation gives back the use of an invitation (its code) held
// for someone who registered, once they're removed before their account
// was set up (Store.UserInvitation, read before).
func (m *Managed) ReleaseInvitation(ctx context.Context, code string) error {
	if code == "" {
		return nil
	}
	inviter, h := inviterOf(m.Mounts)
	if inviter == nil {
		return nil
	}
	return inviter.Release(ctx, h, code)
}

// resend sends the link confirming an address again, to someone waiting
// for it; the answer is the same for anyone.
func (m *Managed) resend(w http.ResponseWriter, r *http.Request) {
	req, ok := m.read(w, r)
	if !ok || !m.checked(w, r, req) || !m.cleanEmail(w, r, &req) {
		return
	}
	if !m.byEmail.allow("resend "+strings.ToLower(req.Email), time.Now()) {
		m.refuse(w, r, problem.RateLimited, "tooManyTries")
		return
	}
	if u, err := m.Store.UserByEmail(r.Context(), req.Email); err == nil && !u.Confirmed && m.canMail() {
		m.sendLink(u, "verify", verifyFor, pageLang(r, m.Store))
	}
	writeOK(w, map[string]bool{"sent": true})
}

// ---- A forgotten password -------------------------------------------------------------

// askReset sends a link to choose a new password, when the email has an
// account here; the answer is the same either way.
func (m *Managed) askReset(w http.ResponseWriter, r *http.Request) {
	req, ok := m.read(w, r)
	if !ok || !m.checked(w, r, req) || !m.cleanEmail(w, r, &req) {
		return
	}
	if !m.canMail() {
		m.refuse(w, r, problem.InvalidRequest, "noMail")
		return
	}
	if !m.byEmail.allow("reset "+strings.ToLower(req.Email), time.Now()) {
		m.refuse(w, r, problem.RateLimited, "tooManyTries")
		return
	}
	u, err := m.Store.UserByEmail(r.Context(), req.Email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		m.fail(w, r, err)
		return
	}
	// In demo mode, passwords stay: no link, the same answer.
	if u != nil && !u.Disabled && !m.Sessions.Demo {
		m.sendLink(u, "reset", resetFor, pageLang(r, m.Store))
	}
	writeOK(w, map[string]bool{"sent": true})
}

// reset takes the link to choose a new password, and the password: it
// ends every other login, confirms the address (the link went there), and
// signs the person in.
func (m *Managed) reset(w http.ResponseWriter, r *http.Request) {
	if m.Sessions.InDemo(w) {
		return
	}
	req, ok := m.read(w, r)
	if !ok || !m.followsRules(w, r, req.Password) {
		return
	}
	// The link first: hashing is slow on purpose, and this page asks no
	// check against scripts. Used up once the password is hashed: a
	// request cut short while hashing leaves it working.
	if _, ok := m.lookLink(w, r, "reset", req.Link); !ok {
		// Refused: a disabled account's link is spent all the same, as
		// before (enabled again, a new link is asked).
		m.Store.TakeEmailLink(r.Context(), "reset", m.hash("reset", req.Link))
		return
	}
	hash, ok := m.hashPassword(w, r, req.Password)
	if !ok {
		return
	}
	u, ok := m.takeLink(w, r, "reset", req.Link)
	if !ok {
		return
	}
	ctx := r.Context()
	err := m.Store.SetPassword(ctx, u.Subject, hash)
	if err == nil {
		err = m.Store.SetMustChange(ctx, u.Subject, false)
	}
	if err == nil && !u.Confirmed {
		if err = m.Store.ConfirmUser(ctx, u.Subject); err == nil {
			m.keepHold(ctx, u.Subject)
		}
	}
	// The emailed link proved the address, and the password is theirs now:
	// an account an admin made is set up.
	if err == nil && (u.SetupPending || u.Unverified) {
		err = m.Store.SetupDone(ctx, u.Subject, false, false)
	}
	if err == nil {
		err = m.Store.DeleteLogins(ctx, u.Subject)
	}
	if err != nil {
		m.fail(w, r, err)
		return
	}
	u.Confirmed, u.MustChange = true, false
	m.startLogin(w, r, u, "/", true)
}

// ---- One's own password ---------------------------------------------------------------

// signinInfo says how the person signed in signs in: their email, and
// whether a forgotten password can be reset by email.
func (m *Managed) signinInfo(w http.ResponseWriter, r *http.Request) {
	_, u := m.current(r)
	if u == nil {
		problem.Send(w, problem.NotAuthenticated, "")
		return
	}
	if !m.ownerHere(w, r) {
		return
	}
	writeOK(w, map[string]any{"email": u.Email, "hasPassword": u.PasswordHash != "", "reset": m.canMail(), "rules": m.rules(r.Context())})
}

// setPassword changes the password, after a fresh login; other browsers
// then sign in again.
func (m *Managed) setPassword(w http.ResponseWriter, r *http.Request) {
	if m.Sessions.InDemo(w) {
		return
	}
	l, u, ok := m.freshUser(w, r)
	if !ok || !m.ownerHere(w, r) {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !decode(r, &req) {
		m.refuse(w, r, problem.InvalidRequest, "")
		return
	}
	hash, ok := m.newPassword(w, r, req.Password)
	if !ok {
		return
	}
	if err := m.Store.SetPassword(r.Context(), u.Subject, hash); err != nil {
		m.fail(w, r, err)
		return
	}
	if err := m.Store.DeleteOtherLogins(r.Context(), u.Subject, l.ID); err != nil {
		m.fail(w, r, err) // as reset and setup links do: rule 109
		return
	}
	writeOK(w, map[string]bool{"hasPassword": true})
}

// ownerHere says whether this browser uses the account owner's profile,
// answering otherwise: the sign-in is the whole account's (SECURITY.md
// rule 38), and whoever uses another profile here shares its login, fresh
// for a few minutes after each sign-in. Before there's an account, there's
// no other profile.
func (m *Managed) ownerHere(w http.ResponseWriter, r *http.Request) bool {
	id, _ := identity.FromContext(r.Context())
	if _, _, err := m.Provisioner.Find(r.Context(), id); errors.Is(err, provision.ErrNoAccount) {
		return true
	}
	c := m.Sessions.CurrentAccount(w, r)
	if c == nil {
		return false
	}
	// No profile chosen yet in this browser (the owner's has a PIN): said
	// so, so the person knows what to do (a screen's code on /link stays).
	if c.Profile == nil {
		m.refuse(w, r, problem.ProfileRequired, "pickProfile")
		return false
	}
	if !c.IsOwner() {
		m.refuse(w, r, problem.OwnerOnly, "ownerOnly")
		return false
	}
	return true
}

// freshUser is the person signed in, if they confirmed it's them in the
// last few minutes; otherwise it answers step-up-required.
func (m *Managed) freshUser(w http.ResponseWriter, r *http.Request) (*store.Login, *store.User, bool) {
	l, u := m.current(r)
	switch {
	case u == nil || !u.Confirmed:
		problem.Send(w, problem.NotAuthenticated, "")
		return nil, nil, false
	case l.Fresh.IsZero() || time.Since(l.Fresh) >= m.FreshFor:
		p := problem.New(problem.StepUpRequired, "")
		p.StepUp, p.StepUpURL = "login", StepUpPath
		problem.Write(w, p)
		return nil, nil, false
	}
	return l, u, true
}

// ---- Helpers --------------------------------------------------------------------------

// read decodes a request from one of the pages, within this browser's
// rate limit.
func (m *Managed) read(w http.ResponseWriter, r *http.Request) (signinRequest, bool) {
	var req signinRequest
	if !m.byIP.allow(clientFrom(identity.ClientIP(r.Context())), time.Now()) {
		m.refuse(w, r, problem.RateLimited, "tooManyTries")
		return req, false
	}
	if !decode(r, &req) || len(req.Password) > password.MaxLength*4 || len(req.Link) > 64 {
		m.refuse(w, r, problem.InvalidRequest, "")
		return req, false
	}
	req.Return = safeReturn(req.Return)
	return req, true
}

// checked says whether a form anyone can send came with its check against
// scripts solved, answering when it didn't.
func (m *Managed) checked(w http.ResponseWriter, r *http.Request, req signinRequest) bool {
	if m.Proof == nil || !m.Proof.Check(req.Challenge, req.Answer) {
		m.refuse(w, r, problem.InvalidRequest, "proof")
		return false
	}
	return true
}

// cleanEmail checks the request's email, answering when it isn't one.
func (m *Managed) cleanEmail(w http.ResponseWriter, r *http.Request, req *signinRequest) bool {
	email, ok := ofmail.CleanAddress(req.Email)
	if !ok {
		m.refuse(w, r, problem.InvalidRequest, "badEmail")
		return false
	}
	req.Email = email
	return true
}

// rules are the password rules now.
func (m *Managed) rules(ctx context.Context) password.Rules {
	r, err := m.Store.PasswordRules(ctx)
	if err != nil {
		m.Logger.Error("reading the password rules failed", "err", err)
	}
	return r
}

// newPassword checks a new password against the rules and hashes it,
// answering what it lacks.
func (m *Managed) newPassword(w http.ResponseWriter, r *http.Request, pw string) (string, bool) {
	if !m.followsRules(w, r, pw) {
		return "", false
	}
	return m.hashPassword(w, r, pw)
}

// followsRules says whether a new password follows the rules, answering
// when it doesn't.
func (m *Managed) followsRules(w http.ResponseWriter, r *http.Request, pw string) bool {
	rules := m.rules(r.Context())
	if lacks := rules.Lacks(pw); lacks != "" {
		key := map[string]string{"length": "lacksLength", "digit": "lacksDigit", "special": "lacksSpecial"}[lacks]
		detail := strings.ReplaceAll(signinTexts[m.textLang(r)][key], "{n}", strconv.Itoa(rules.MinLength))
		problem.Send(w, problem.InvalidRequest, detail)
		return false
	}
	return true
}

// textLang is the language of an answer: the account's, for someone
// signed in who has one (what the site shows), else the page's.
func (m *Managed) textLang(r *http.Request) string {
	if _, u := m.current(r); u != nil {
		if a, err := m.Store.AccountBySubject(r.Context(), u.Subject); err == nil {
			code, _, _ := strings.Cut(strings.ToLower(a.Language), "-")
			if _, ok := signinTexts[code]; ok {
				return code
			}
		}
	}
	return pageLang(r, m.Store)
}

// hashPassword hashes a new password, a few at a time (it's slow on
// purpose).
func (m *Managed) hashPassword(w http.ResponseWriter, r *http.Request, pw string) (string, bool) {
	select {
	case m.hashing <- struct{}{}:
	case <-r.Context().Done():
		return "", false
	}
	hash, err := password.Hash(pw)
	<-m.hashing
	if err != nil {
		m.fail(w, r, err)
		return "", false
	}
	return hash, true
}

// lookLink is takeLink without using the link up.
func (m *Managed) lookLink(w http.ResponseWriter, r *http.Request, purpose, link string) (*store.User, bool) {
	if len(link) != 43 {
		m.refuse(w, r, problem.SigninFailed, "oldLink")
		return nil, false
	}
	subject, err := m.Store.PeekEmailLink(r.Context(), purpose, m.hash(purpose, link))
	if errors.Is(err, store.ErrNotFound) {
		m.refuse(w, r, problem.SigninFailed, "oldLink")
		return nil, false
	}
	if err != nil {
		m.fail(w, r, err)
		return nil, false
	}
	u, err := m.Store.UserBySubject(r.Context(), subject)
	if err != nil || u.Disabled {
		m.refuse(w, r, problem.SigninFailed, "oldLink")
		return nil, false
	}
	return u, true
}

// takeLink uses up a link from an email, answering when it doesn't work.
func (m *Managed) takeLink(w http.ResponseWriter, r *http.Request, purpose, link string) (*store.User, bool) {
	if len(link) != 43 {
		m.refuse(w, r, problem.SigninFailed, "oldLink")
		return nil, false
	}
	subject, err := m.Store.TakeEmailLink(r.Context(), purpose, m.hash(purpose, link))
	if errors.Is(err, store.ErrNotFound) {
		m.refuse(w, r, problem.SigninFailed, "oldLink")
		return nil, false
	}
	if err != nil {
		m.fail(w, r, err)
		return nil, false
	}
	u, err := m.Store.UserBySubject(r.Context(), subject)
	if err != nil || u.Disabled {
		m.refuse(w, r, problem.SigninFailed, "oldLink")
		return nil, false
	}
	return u, true
}

// sendLink sends someone a link: to confirm their address ("verify", to
// /signin) or to choose a new password ("reset", to /reset). The link is
// saved in the background too, with the email: saving it takes time only
// when there's someone to send it to (rule 101).
func (m *Managed) sendLink(u *store.User, purpose string, validFor time.Duration, lang string) {
	token := randomToken()
	// ?confirm=1: someone signed in already (a copied setup link, the
	// reminder) isn't sent on before the page reads the link.
	where := signinPagePath + "?confirm=1#verify="
	if purpose == "reset" {
		where = resetPagePath + "#reset="
	}
	m.sendAfter(u.Email, lang, purpose, strings.TrimSuffix(m.SiteURL, "/")+where+token, func(ctx context.Context) error {
		return m.Store.AddEmailLink(ctx, store.EmailLink{Subject: u.Subject, LinkHash: m.hash(purpose, token),
			Purpose: purpose, Expires: time.Now().Add(validFor)})
	})
}

// send sends an email in the background: how long sending takes would
// otherwise tell who has an account. It's in the account's language when
// the person has one, else the page's.
func (m *Managed) send(to, lang, name, link string) { m.sendAfter(to, lang, name, link, nil) }

// sendAfter is send, once first (when not nil) worked.
func (m *Managed) sendAfter(to, lang, name, link string, first func(context.Context) error) {
	sender := m.mailer()
	if sender == nil {
		return
	}
	m.sendings.Add(1)
	go func() {
		defer m.sendings.Done()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if first != nil {
			if err := first(ctx); err != nil {
				m.Logger.Error("saving an email's link failed", "email", name, "err", err)
				return
			}
		}
		msg, err := m.Emails.Write(ctx, name, m.mailLang(ctx, to, lang), emails.Vars{Link: link})
		if err == nil {
			err = sender.SendMessage(ctx, to, msg)
		}
		if err != nil {
			m.Logger.Error("sending an email failed", "email", name, "err", err)
		}
	}()
}

// Mailer sends one email (mail.Sender).
type Mailer interface {
	SendMessage(ctx context.Context, to string, m ofmail.Message) error
}

func (m *Managed) mailer() Mailer {
	if m.Mail == nil {
		return nil
	}
	return m.Mail()
}

// canMail says whether emails with links can be sent: an SMTP server, and
// the site's address for the links.
func (m *Managed) canMail() bool { return m.mailer() != nil && m.SiteURL != "" }

// CanMail is canMail, for the control panel.
func (m *Managed) CanMail() bool { return m.canMail() }

// refuse answers with a problem whose detail is the page's text for key,
// in the visitor's language.
func (m *Managed) refuse(w http.ResponseWriter, r *http.Request, t problem.Type, key string) {
	detail := ""
	if key != "" {
		detail = signinTexts[m.textLang(r)][key]
	}
	problem.Send(w, t, detail)
}

func (m *Managed) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return // the client left: nobody to answer, nothing wrong
	}
	m.Logger.Error("sign-in failed", "err", err)
	m.refuse(w, r, problem.Internal, "failed")
}

// hash is the keyed hash of a link, in its purpose's own domain.
func (m *Managed) hash(kind string, parts ...string) []byte {
	h := hmac.New(sha256.New, m.CodeKey)
	h.Write([]byte(kind))
	for _, p := range parts {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	return h.Sum(nil)
}

// Wait waits for emails being sent; for tests.
func (m *Managed) Wait() { m.sendings.Wait() }

// randomToken is 256 random bits, as 43 URL-safe characters.
func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---- Shared with Auth -----------------------------------------------------------------

// admit lets a request for the site's pages through when the visitor has
// an identity and is allowed. Otherwise it answers itself, sending a page
// visit to signIn and back, and reports false.
func admit(w http.ResponseWriter, r *http.Request, prov *provision.Provisioner, ret, signIn string) bool {
	if id, ok := identity.FromContext(r.Context()); ok {
		if prov.Allowed(id) != nil {
			problem.Send(w, problem.AccountNotAllowed, "")
			return false
		}
		return true
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	if dest == "document" || (dest == "" && strings.Contains(r.Header.Get("Accept"), "text/html")) {
		target := signIn + "?" + url.Values{"return": {safeReturn(ret)}}.Encode()
		http.Redirect(w, r, target, http.StatusFound)
		return false
	}
	problem.Send(w, problem.NotAuthenticated, "")
	return false
}

// mailLang is the language of an email to someone: their account's when
// they have one, else the browser's.
func (m *Managed) mailLang(ctx context.Context, email, browser string) string {
	u, err := m.Store.UserByEmail(ctx, email)
	if err != nil {
		return browser
	}
	acct, err := m.Store.AccountBySubject(ctx, u.Subject)
	if err != nil {
		return browser
	}
	tag, err := m.Store.LanguageOf(ctx, acct)
	if err != nil || tag == "" {
		return browser
	}
	return tag
}

// pageLang is the visitor's language among the pages': the first of
// theirs they have, else the server's default language (st's, when the
// pages have it), else English.
func pageLang(r *http.Request, st *store.Store) string {
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		code, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if _, ok := signinTexts[code]; ok {
			return code
		}
	}
	if st != nil {
		if _, def, _, err := st.Languages(r.Context()); err == nil {
			code, _, _ := strings.Cut(strings.ToLower(def), "-")
			if _, ok := signinTexts[code]; ok {
				return code
			}
		}
	}
	return "en"
}

// limiterKeys caps how many keys a windowLimiter keeps. Past it, the key
// quiet for longest is forgotten: a flood of new keys (from many IPv6
// networks, say) can't grow memory or slow every call, and it never
// refuses a newcomer, which would lock everyone out during one.
const limiterKeys = 10_000

// windowLimiter allows each key max events per window. Keys are kept in
// the order of their last event, oldest first, so those quiet for a whole
// window are forgotten from the front, without looking at the others.
type windowLimiter struct {
	max    int
	window time.Duration
	mu     sync.Mutex
	keys   map[string]*list.Element // of *limited, in order
	order  list.List
}

// limited is one key's events within the window, oldest first.
type limited struct {
	key    string
	events []time.Time
}

// forget clears key's tries.
func (l *windowLimiter) forget(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.keys[key]; ok {
		l.order.Remove(e)
		delete(l.keys, key)
	}
}

func (l *windowLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil {
		l.keys = map[string]*list.Element{}
	}
	// Forget the keys quiet for a window: they're at the front.
	for e := l.order.Front(); e != nil; e = l.order.Front() {
		k := e.Value.(*limited)
		if now.Sub(k.events[len(k.events)-1]) < l.window {
			break
		}
		l.order.Remove(e)
		delete(l.keys, k.key)
	}
	e, ok := l.keys[key]
	if !ok {
		if len(l.keys) >= limiterKeys {
			// Full: the quietest key goes, unless it's at its cap (a key
			// blocked stays blocked, however many others come); one at
			// its cap only when all are.
			drop := l.order.Front()
			for e := drop; e != nil; e = e.Next() {
				if !l.capped(e.Value.(*limited), now) {
					drop = e
					break
				}
			}
			l.order.Remove(drop)
			delete(l.keys, drop.Value.(*limited).key)
		}
		e = l.order.PushBack(&limited{key: key})
		l.keys[key] = e
	}
	k := e.Value.(*limited)
	kept := k.events[:0]
	for _, t := range k.events {
		if now.Sub(t) < l.window {
			kept = append(kept, t)
		}
	}
	k.events = kept
	if len(kept) >= l.max {
		return false
	}
	k.events = append(kept, now)
	l.order.MoveToBack(e)
	return true
}

// capped says whether k's events within the window are at the limit.
func (l *windowLimiter) capped(k *limited, now time.Time) bool {
	n := 0
	for _, t := range k.events {
		if now.Sub(t) < l.window {
			n++
		}
	}
	return n >= l.max
}

// undo takes back the event counted for key at t.
func (l *windowLimiter) undo(key string, t time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.keys[key]
	if !ok {
		return
	}
	k := e.Value.(*limited)
	if i := slices.Index(k.events, t); i >= 0 {
		k.events = slices.Delete(k.events, i, i+1)
	}
	if len(k.events) == 0 {
		l.order.Remove(e)
		delete(l.keys, key)
	}
}
