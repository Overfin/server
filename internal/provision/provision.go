// Package provision creates an account and its owner profile the first
// time someone logs in. Accounts need no Jellyfin user of their own:
// Overfin's one Jellyfin account serves everyone (SECURITY.md rule 4).
// Profiles from before that may still have one, which goes with them.
// Only identities in the required group are provisioned, at a limited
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
	"slices"
	"sync"
	"time"

	"github.com/overfin/server/internal/identity"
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
	// ErrAnonymous: anonymous visitors have no account.
	ErrAnonymous = errors.New("provision: anonymous visitors have no account")
	// ErrNoAccount: this identity has no account yet.
	ErrNoAccount = errors.New("provision: no account yet")
	// ErrAccountExists: this identity already has an account.
	ErrAccountExists = errors.New("provision: account already exists")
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
	// mu serializes account creation and adoption. Both are rare, and
	// serializing them rules out two accounts for one person.
	mu      sync.Mutex
	limiter bucket
}

// Find returns the account and owner profile for id, or ErrNoAccount.
func (p *Provisioner) Find(ctx context.Context, id identity.Identity) (*store.Account, *store.Profile, error) {
	if id.Anonymous {
		return nil, nil, ErrAnonymous
	}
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

// Hooks give modules a say in creating an account. Both run under the
// creation lock. Before runs when nothing is created yet; an error refuses.
// After runs once the account exists; an error undoes it.
type Hooks struct {
	Before func(ctx context.Context) error
	After  func(ctx context.Context, acct *store.Account, owner *store.Profile) error
}

func (h *Hooks) before(ctx context.Context) error {
	if h == nil || h.Before == nil {
		return nil
	}
	return h.Before(ctx)
}

func (h *Hooks) after(ctx context.Context, acct *store.Account, owner *store.Profile) error {
	if h == nil || h.After == nil {
		return nil
	}
	return h.After(ctx, acct, owner)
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

// Create makes a fresh account with a new Jellyfin user, or returns
// ErrAccountExists.
func (p *Provisioner) Create(ctx context.Context, id identity.Identity, hooks *Hooks) (*store.Account, *store.Profile, error) {
	if err := p.allowed(id); err != nil {
		return nil, nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	// Checked under the lock: someone may have just created it.
	if _, _, err := p.Find(ctx, id); !errors.Is(err, ErrNoAccount) {
		if err == nil {
			return nil, nil, ErrAccountExists
		}
		return nil, nil, err
	}
	if !p.limiter.allow(time.Now()) {
		return nil, nil, ErrRateLimited
	}
	if err := hooks.before(ctx); err != nil {
		return nil, nil, err
	}
	acct, owner, err := p.create(ctx, id.Subject)
	if err != nil {
		return nil, nil, err
	}
	if err := hooks.after(ctx, acct, owner); err != nil {
		// Undone whole: the account and its Jellyfin users go.
		if _, derr := p.DeleteAccount(ctx, acct.ID); derr != nil {
			p.Logger.Error("undoing an account failed", "account", p.logID(acct.ID), "err", derr)
		}
		return nil, nil, err
	}
	// Read back whole: its template, which an invitation may have chosen.
	acct, owner, err = p.Find(ctx, id)
	if err == nil && p.Created != nil {
		p.Created(acct)
	}
	return acct, owner, err
}

// allowed checks the parts of rule 23 that don't need the database.
// Allowed reports whether id may use this instance at all: not anonymous,
// and in the required group if there is one.
func (p *Provisioner) Allowed(id identity.Identity) error { return p.allowed(id) }

func (p *Provisioner) allowed(id identity.Identity) error {
	if id.Anonymous {
		return ErrAnonymous
	}
	if p.RequiredGroup != "" && !slices.Contains(id.Groups, p.RequiredGroup) {
		p.Logger.Info("provisioning refused: not in required group", "user", p.logID(id.Subject))
		return ErrNotAllowed
	}
	return nil
}

// existing is an account set up already, with its owner profile.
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

// create makes a new account. It needs no Jellyfin user of its own:
// Overfin's one Jellyfin account serves everyone.
func (p *Provisioner) create(ctx context.Context, subject string) (*store.Account, *store.Profile, error) {
	acct, prof, err := p.Store.CreateAccount(ctx, subject, store.NewOwner{Name: OwnerProfileName})
	if err != nil {
		return nil, nil, err
	}
	p.Logger.Info("account provisioned", "user", p.logID(subject))
	return acct, prof, nil
}

// AddProfile creates another profile in an account. It needs no Jellyfin
// user of its own, and a kids profile's ceilings are Overfin's to apply.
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
		b.tokens = min(burst, b.tokens+now.Sub(b.last).Seconds()/interval.Seconds())
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
