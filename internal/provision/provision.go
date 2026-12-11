// Package provision creates an account and its owner profile the first
// time someone logs in. Only identities in the required group are provisioned, at a limited
// rate (rule 23).
package provision

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/personal"
	"github.com/overfin/server/internal/store"
)

var (
	// ErrNotAllowed: the identity isn't in the required group, or its
	// account is disabled.
	ErrNotAllowed = errors.New("provision: not allowed")
	// ErrExpired: the operator set an end to the account's access, and it
	// has passed.
	ErrExpired = errors.New("provision: account expired")
	// ErrRateLimited: too many new accounts in a short time.
	ErrRateLimited = errors.New("provision: rate limited")
	// ErrNoAccount: this identity has no account yet.
	ErrNoAccount = errors.New("provision: no account yet")
	// ErrAccountExists: this identity already has an account.
	ErrAccountExists = errors.New("provision: account already exists")
	// ErrClaimFailed: wrong username or password, deliberately not saying
	// which.
	ErrClaimFailed = errors.New("provision: claim failed")
	// ErrClaimNotAllowed: the credentials were right, but that account's
	// history can't be copied here (copied into another account already,
	// this account brought one already, or a kids profile).
	ErrClaimNotAllowed = errors.New("provision: claim not allowed")
)

// OwnerProfileName is the display name of a new account's first profile.
// Users rename it later.
const OwnerProfileName = "Main"

// Provisioner hands out accounts.
type Provisioner struct {
	Store         *store.Store
	RequiredGroup string
	// AdminGroup is the control panel's group: its members need no
	// invitation for their own account.
	AdminGroup string
	LogKey     []byte // keys.LogID, for pseudonymous log entries
	Logger     *slog.Logger
	// Created, when set, is told of each account made (notices). It must
	// not block.
	Created func(acct *store.Account)
	// Shared are the locks and limits every Provisioner of the run holds
	// in common: a rebuild (a reload, a setting saved in the panel) makes a
	// new one, which mustn't lift them, nor make a second account for one
	// person beside the first one's. Nil: its own.
	Shared *Shared
	own    Shared
}

// Shared is what Provisioners hold in common: creation's lock and rate,
// history copies' lock and failed tries.
type Shared struct {
	// mu serializes account creation (a new account with a copied history
	// too). It rules out two accounts for one person.
	mu sync.Mutex
	// copying serializes history copies, so one old account is copied
	// once: taken before mu (CopyIn), or alone (CopyInto), whose talking
	// to another server (up to copyTimeout) then never holds up sign-ups,
	// not even through a CopyIn waiting for it.
	copying  sync.Mutex
	limiter  bucket
	attempts failures
}

// shared is the Provisioner's Shared, or its own.
func (p *Provisioner) shared() *Shared {
	if p.Shared != nil {
		return p.Shared
	}
	return &p.own
}

// Find returns the account and owner profile for id, or ErrNoAccount.
func (p *Provisioner) Find(ctx context.Context, id identity.Identity) (*store.Account, *store.Profile, error) {
	acct, prof, err := p.existing(ctx, id.Subject)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, ErrNoAccount
	}
	if err != nil {
		return nil, nil, err
	}
	// The required group is checked on every request, not only at
	// creation: someone taken out of it is out as soon as Overfin knows
	// (rule 25).
	if p.RequiredGroup != "" && !slices.Contains(id.Groups, p.RequiredGroup) {
		return nil, nil, ErrNotAllowed
	}
	return acct, prof, nil
}

// Hooks give modules a say in creating an account. All run under the
// creation lock. Present says the person is still there to make it for
// (not removed since they signed in: Excluding), checked right before it's
// made; an error refuses. Before runs when nothing is created yet; an
// error refuses. Plan, after Before, shapes the account. After runs once
// the account's rows are written, before they're committed
// (store.NewAccount's Writing); an error leaves nothing of it.
type Hooks struct {
	Present func(ctx context.Context) error
	Before  func(ctx context.Context) error
	Plan    func() store.AccountPlan
	After   func(ctx context.Context, acct *store.Account, owner *store.Profile) error
}

func (h *Hooks) before(ctx context.Context) error {
	if err := h.present(ctx); err != nil || h == nil || h.Before == nil {
		return err
	}
	return h.Before(ctx)
}

func (h *Hooks) present(ctx context.Context) error {
	if h == nil || h.Present == nil {
		return nil
	}
	return h.Present(ctx)
}

// Excluding runs f while no account is being made: a change to who may
// have one (removing someone) then lands wholly before a creation, which
// sees it (Hooks.Present), or wholly after.
func (p *Provisioner) Excluding(f func() error) error {
	p.shared().mu.Lock()
	defer p.shared().mu.Unlock()
	return f()
}

// account is the new account the hooks shape, for subject.
func (h *Hooks) account(subject string) store.NewAccount {
	n := store.NewAccount{Subject: subject, Owner: store.NewOwner{Name: OwnerProfileName}}
	if h != nil && h.Plan != nil {
		n.Plan = h.Plan()
	}
	if h != nil {
		n.Writing = h.After
	}
	return n
}

// Ensure returns the account for id, creating a fresh one on the first
// visit.
func (p *Provisioner) Ensure(ctx context.Context, id identity.Identity, hooks *Hooks) (*store.Account, *store.Profile, error) {
	acct, prof, err := p.Find(ctx, id)
	if !errors.Is(err, ErrNoAccount) {
		return acct, prof, err
	}
	acct, prof, err = p.Create(ctx, id, hooks)
	if errors.Is(err, ErrAccountExists) {
		// Another request created it in the meantime; that's the one.
		return p.Find(ctx, id)
	}
	return acct, prof, err
}

// Create makes a fresh account, or returns
// ErrAccountExists.
func (p *Provisioner) Create(ctx context.Context, id identity.Identity, hooks *Hooks) (*store.Account, *store.Profile, error) {
	if err := p.allowed(id); err != nil {
		return nil, nil, err
	}
	p.shared().mu.Lock()
	defer p.shared().mu.Unlock()

	// Checked under the lock: someone may have just created it.
	if _, _, err := p.Find(ctx, id); !errors.Is(err, ErrNoAccount) {
		if err == nil {
			return nil, nil, ErrAccountExists
		}
		return nil, nil, err
	}
	if !p.shared().limiter.allow(time.Now()) {
		return nil, nil, ErrRateLimited
	}
	// Refused (no invitation, say): no account made, none counted.
	if err := hooks.before(ctx); err != nil {
		p.shared().limiter.giveBack()
		return nil, nil, err
	}
	if err := p.create(ctx, hooks.account(id.Subject)); err != nil {
		p.shared().limiter.giveBack()
		return nil, nil, err
	}
	// Read back whole: its template, which an invitation may have chosen.
	acct, owner, err := p.Find(ctx, id)
	if err == nil && p.Created != nil {
		p.Created(acct)
	}
	return acct, owner, err
}

// allowed checks the parts of rule 23 that don't need the database.
// Allowed reports whether id may use this instance at all: in the required
// group if there is one.
func (p *Provisioner) Allowed(id identity.Identity) error { return p.allowed(id) }

func (p *Provisioner) allowed(id identity.Identity) error {
	if p.RequiredGroup != "" && !slices.Contains(id.Groups, p.RequiredGroup) {
		p.Logger.Info("provisioning refused: not in required group", "user", p.logID(id.Subject))
		return ErrNotAllowed
	}
	return nil
}

// copied is a history read from another server.
type copied struct {
	server, user string
	states       []store.Personal
	skipped      int
}

// copyTimeout bounds a whole history copy from another server.
const copyTimeout = 5 * time.Minute

// fetch signs in to the other server as the person (subject, for limiting
// failed tries), checks that their account there wasn't copied already,
// reads their history and signs out. Callers hold p.shared().copying.
func (p *Provisioner) fetch(ctx context.Context, from *personal.Server, username, password string, history History,
	subject string, now time.Time) (copied, error) {
	// Another server: bounded (a new account's copy holds sign-ups meanwhile).
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	// Its ID keys the one-copy rule, whatever address it's reached at.
	server, err := from.ServerID(ctx)
	if err != nil {
		return copied{}, err
	}
	token, userID, err := from.Authenticate(ctx, "overfin-migration", username, password)
	if err != nil {
		if personal.IsStatus(err, http.StatusUnauthorized) || personal.IsStatus(err, http.StatusForbidden) ||
			personal.IsStatus(err, http.StatusNotFound) || personal.IsStatus(err, http.StatusBadRequest) {
			p.shared().attempts.fail(subject, now)
			p.shared().attempts.fail(oldUser(username), now)
			p.Logger.Info("history copy failed: wrong credentials", "user", p.logID(subject))
			return copied{}, ErrClaimFailed
		}
		return copied{}, err
	}
	a := personal.Auth{Token: token, DeviceID: "overfin-migration"}
	defer func() {
		if err := from.Logout(context.WithoutCancel(ctx), a); err != nil {
			p.Logger.Warn("could not sign out of the other server", "err", err)
		}
	}()
	// Checked under the lock, so two people can't copy the same account.
	if into, err := p.Store.CopiedInto(ctx, server, userID); err != nil {
		return copied{}, err
	} else if into != "" {
		p.Logger.Warn("history copy refused: copied into another account already", "user", p.logID(subject))
		return copied{}, ErrClaimNotAllowed
	}
	states, skipped, err := history(ctx, from, a, userID)
	if err != nil {
		return copied{}, err
	}
	return copied{server: server, user: userID, states: states, skipped: skipped}, nil
}

// CopyInto copies the history someone had on another Jellyfin server into
// one of their profiles here, merged with what's there, as CopyIn does for
// a new account: once per account (until an admin allows it again), never
// into a kids profile.
func (p *Provisioner) CopyInto(ctx context.Context, subject, accountID string, profile *store.Profile, from *personal.Server,
	username, password string, history History) error {
	if profile.Kind == "kids" {
		return ErrClaimNotAllowed
	}
	now := time.Now()
	if !p.shared().attempts.allow(subject, now) || !p.shared().attempts.allow(oldUser(username), now) {
		return ErrRateLimited
	}
	p.shared().copying.Lock()
	defer p.shared().copying.Unlock()
	// The time again: another copy may have held the lock minutes, and a
	// failure stamped that much earlier would leave the count early.
	now = time.Now()
	// Again under the lock: tries sent together all passed the first check
	// while none had failed yet (fetch counts a failure under the lock).
	if !p.shared().attempts.allow(subject, now) || !p.shared().attempts.allow(oldUser(username), now) {
		return ErrRateLimited
	}
	if _, done, err := p.Store.AccountCopy(ctx, accountID); err != nil {
		return err
	} else if done {
		return ErrClaimNotAllowed
	}
	got, err := p.fetch(ctx, from, username, password, history, subject, now)
	if err != nil {
		return err
	}
	// Merged first: a merge done twice is the same, so if the record
	// fails, trying again is harmless.
	if err := p.Store.MergePersonal(ctx, profile.ID, got.states); err != nil {
		return err
	}
	// Recorded even if the visitor leaves now: merged and not recorded,
	// it could be copied into another account (rule 87).
	if err := p.Store.RecordCopy(context.WithoutCancel(ctx), got.server, got.user, accountID); err != nil {
		return err
	}
	p.shared().attempts.reset(subject)
	p.shared().attempts.reset(oldUser(username))
	p.Logger.Info("a history was copied into an account", "user", p.logID(subject),
		"titles", len(got.states), "left out", got.skipped)
	return nil
}

// History reads what a user did on another Jellyfin server, signed in as
// them (personal.FromServer).
type History func(ctx context.Context, jf *personal.Server, a personal.Auth, userID string) ([]store.Personal, int, error)

// CopyIn makes a fresh account with the history the visitor had on another
// Jellyfin server, from: their username and password there prove it's
// theirs, and are used for that one sign-in, never kept (SECURITY.md rule
// 87). Overfin signs out again and changes nothing there. An account there
// is copied into one Overfin account only. The account gates and features'
// hooks apply as to any new account.
func (p *Provisioner) CopyIn(ctx context.Context, id identity.Identity, from *personal.Server, username, password string,
	history History, hooks *Hooks) (*store.Account, *store.Profile, error) {
	if err := p.allowed(id); err != nil {
		return nil, nil, err
	}
	now := time.Now()
	if !p.shared().attempts.allow(id.Subject, now) || !p.shared().attempts.allow(oldUser(username), now) {
		return nil, nil, ErrRateLimited
	}

	// copying first: waiting for another copy (CopyInto's) holds up
	// nobody's sign-up.
	p.shared().copying.Lock()
	defer p.shared().copying.Unlock()
	now = time.Now() // as CopyInto does
	// Again under the lock, as CopyInto does.
	if !p.shared().attempts.allow(id.Subject, now) || !p.shared().attempts.allow(oldUser(username), now) {
		return nil, nil, ErrRateLimited
	}
	// A new account's checks under the accounts' lock, then the old server
	// asked without it: that can take minutes, and other people's sign-ups
	// don't wait for it.
	if err := p.copyGates(ctx, id, hooks, now); err != nil {
		return nil, nil, err
	}
	got, err := p.fetch(ctx, from, username, password, history, id.Subject, now)
	p.shared().mu.Lock()
	defer p.shared().mu.Unlock()
	if err != nil {
		p.shared().limiter.giveBack()
		return nil, nil, err
	}
	// Someone may have made it meanwhile (signing in elsewhere).
	if _, _, err := p.Find(ctx, id); !errors.Is(err, ErrNoAccount) {
		p.shared().limiter.giveBack()
		if err == nil {
			return nil, nil, ErrAccountExists
		}
		return nil, nil, err
	}

	// Asked again: they may have been removed while the old server was.
	if err := hooks.present(ctx); err != nil {
		p.shared().limiter.giveBack()
		return nil, nil, err
	}
	n := hooks.account(id.Subject)
	n.Copy = &store.CopiedHistory{Server: got.server, User: got.user, States: got.states}
	if err := p.create(ctx, n); err != nil {
		p.shared().limiter.giveBack()
		return nil, nil, err
	}
	states, skipped := got.states, got.skipped
	p.shared().attempts.reset(id.Subject)
	p.shared().attempts.reset(oldUser(username))
	p.Logger.Info("account made with a copied history", "user", p.logID(id.Subject),
		"titles", len(states), "left out", skipped)
	// Read back whole, as Create does (an invitation's template), and
	// told like any account made: its "joined" notice.
	acct, owner, err := p.Find(ctx, id)
	if err == nil && p.Created != nil {
		p.Created(acct)
	}
	return acct, owner, err
}

// copyGates is what CopyIn checks before asking the old server, under the
// accounts' lock: no account yet, the new accounts' rate, the features'
// say (an invitation). The rate's token is taken: CopyIn gives it back
// if no account comes of it.
func (p *Provisioner) copyGates(ctx context.Context, id identity.Identity, hooks *Hooks, now time.Time) error {
	p.shared().mu.Lock()
	defer p.shared().mu.Unlock()
	if _, _, err := p.Find(ctx, id); !errors.Is(err, ErrNoAccount) {
		if err == nil {
			return ErrAccountExists
		}
		return err
	}
	if !p.shared().limiter.allow(now) {
		return ErrRateLimited
	}
	// Features have their say first (an invitation, say), before the old
	// server is even asked. Refused: none counted.
	if err := hooks.before(ctx); err != nil {
		p.shared().limiter.giveBack()
		return err
	}
	return nil
}

func (p *Provisioner) existing(ctx context.Context, subject string) (*store.Account, *store.Profile, error) {
	acct, err := p.Store.AccountBySubject(ctx, subject)
	if err != nil {
		return nil, nil, err
	}
	if acct.Disabled {
		return nil, nil, ErrNotAllowed
	}
	if acct.Expired(time.Now()) {
		return nil, nil, ErrExpired
	}
	profiles, err := p.Store.Profiles(ctx, acct.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(profiles) == 0 || !profiles[0].Owner {
		return nil, nil, fmt.Errorf("provision: account %s has no owner profile", acct.ID)
	}
	return acct, profiles[0], nil
}

// create makes a new account, all of it at once (store.MakeAccount).
func (p *Provisioner) create(ctx context.Context, n store.NewAccount) error {
	if _, _, err := p.Store.MakeAccount(ctx, n); err != nil {
		return err
	}
	p.Logger.Info("account provisioned", "user", p.logID(n.Subject))
	return nil
}

// AddProfile creates another profile in an account. A kids profile's
// ceilings are Overfin's to apply.
func (p *Provisioner) AddProfile(ctx context.Context, accountID string, np store.NewProfile, maxProfiles int) (*store.Profile, error) {
	return p.Store.AddProfile(ctx, accountID, np, maxProfiles)
}

// DeleteAccount deletes an account and everything Overfin holds about it,
// watch history included. It returns the account's profiles, as they were.
func (p *Provisioner) DeleteAccount(ctx context.Context, accountID string) ([]*store.Profile, error) {
	profiles, err := p.Store.Profiles(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if err := p.Store.DeleteAccount(ctx, accountID); err != nil {
		return nil, err
	}
	p.Logger.Info("account deleted", "account", p.logID(accountID))
	return profiles, nil
}

// LogID is how logs name a user, an account or a profile: a keyed hash of
// their subject or ID, so logs can correlate events without naming anyone
// (SECURITY.md rule 54).
func (p *Provisioner) LogID(id string) string { return p.logID(id) }

func (p *Provisioner) logID(id string) string {
	h := hmac.New(sha256.New, p.LogKey)
	h.Write([]byte(id))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// ---- Claim attempts -----------------------------------------------------------

// failures counts failed claims per identity, and per username on the
// old server (oldUser): at most maxFailures within failureWindow, so the
// claim endpoint can't be used to guess passwords, nor many identities
// to guess one person's there (whose own server may lock them out).
type failures struct {
	mu   sync.Mutex
	seen map[string][]time.Time
}

const (
	maxFailures   = 5
	failureWindow = 15 * time.Minute
)

func (f *failures) recent(subject string, now time.Time) []time.Time {
	var keep []time.Time
	for _, t := range f.seen[subject] {
		if now.Sub(t) < failureWindow {
			keep = append(keep, t)
		}
	}
	return keep
}

func (f *failures) allow(subject string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.recent(subject, now)) < maxFailures
}

func (f *failures) fail(subject string, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = make(map[string][]time.Time)
	}
	// Those whose failures are all past the window go, now and then.
	if len(f.seen) >= 1024 {
		for k := range f.seen {
			if len(f.recent(k, now)) == 0 {
				delete(f.seen, k)
			}
		}
	}
	f.seen[subject] = append(f.recent(subject, now), now)
}

func (f *failures) reset(subject string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.seen, subject)
}

// oldUser keys failures by a username on the old server.
func oldUser(username string) string { return "old-server:" + strings.ToLower(username) }

// ---- Rate limit ---------------------------------------------------------------

// bucket allows bursts of up to burst new accounts, refilling one every
// interval. The zero value uses the defaults.
type bucket struct {
	tokens float64
	last   time.Time
}

const (
	burst    = 10
	interval = 6 * time.Second
)

func (b *bucket) allow(now time.Time) bool {
	if b.last.IsZero() {
		b.tokens = burst
	} else {
		// A time before the last one (read before waiting on a lock)
		// adds nothing, nor moves the last one back.
		b.tokens = min(burst, b.tokens+max(now.Sub(b.last), 0).Seconds()/interval.Seconds())
	}
	b.last = later(b.last, now)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// giveBack returns the token allow took, for an account not made after
// all.
func (b *bucket) giveBack() { b.tokens = min(burst, b.tokens+1) }

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
