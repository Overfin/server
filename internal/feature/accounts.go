package feature

import (
	"context"
	"net/http"
	"time"

	"github.com/overfin/server/internal/creation"
	"github.com/overfin/server/internal/problem"
)

// AccountGate is implemented by a feature with a say in creating accounts:
// whether one may be created for a visitor, and what it starts with. Both
// methods run under the core's account-creation lock, so two creations never
// race (two people can't both redeem a single-use invitation).
type AccountGate interface {
	// NewAccount runs before an account is created for the visitor making
	// r. Return a *Refusal to refuse it, a plan to shape it, or nil and nil
	// to have no opinion. Nothing is created yet. Adopting(ctx) tells
	// whether the visitor is bringing an existing account over.
	NewAccount(ctx context.Context, h Host, r *http.Request) (*AccountPlan, error)
	// AccountCreated runs once the account and its plan are written, just
	// before they're committed, with the plan this feature gave (nil if
	// none). An error leaves no account. The feature writes its own
	// database only (h.DB()); the account may still fail to commit after
	// it, so what it writes must be safe to keep for an account that never
	// came (an invitation's use counted, say).
	AccountCreated(ctx context.Context, h Host, r *http.Request, accountID string, plan *AccountPlan) error
}

// AccountPlan shapes a new account. Zero fields leave the defaults. An
// account always starts with its owner profile alone: the template sets how
// many more its owner may create, and the owner creates them.
type AccountPlan struct {
	// Template is the account template's ID; empty for Default.
	Template string
	// Expires is when the account's access ends; zero for never.
	Expires time.Time
	// Label is the operator's label for it, shown in the control panel.
	Label string
	// Ref is the feature's own reference (an invitation's ID, say), given
	// back to AccountCreated.
	Ref string
}

// Refusal refuses an account; the visitor is answered with Type.
type Refusal struct {
	Type   ProblemType
	Detail string
}

func (r *Refusal) Error() string { return "feature: account refused: " + string(r.Type) }

// InvitationRequired refuses an account for want of a valid invitation.
const InvitationRequired ProblemType = problem.InvitationRequired

// Adopting reports, in an AccountGate's methods, whether the account is
// being created by bringing an existing one over (Visitor.Copy) rather
// than as a new one.
func Adopting(ctx context.Context) bool { return creation.IsAdopting(ctx) }

// Admin reports, in an AccountGate's methods, whether the account is for
// one of the site's admins (in the control panel's group, by their login).
func Admin(ctx context.Context) bool { return creation.IsAdmin(ctx) }

// AccountTemplate is an account template: what an account on it may do.
type AccountTemplate struct {
	ID          string
	Name        string
	MaxStreams  int
	MaxProfiles int
}

// Admitted reports, in an AccountGate's methods, whether Overfin's own
// sign-in already let the person in (an admin made them): no invitation is
// required then. Someone who registered isn't admitted: their account
// comes from the use of an invitation held for them (Inviter.Hold).
func Admitted(ctx context.Context) bool { return creation.IsAdmitted(ctx) }

// Held is, in an AccountGate's methods, the invitation the person
// registered with, when they registered with Overfin's own sign-in: their
// hold on a use of it (Inviter.Hold), or, for a registration from before
// holds, its code. "" for anyone else.
func Held(ctx context.Context) (string, error) {
	load := creation.HeldBy(ctx)
	if load == nil {
		return "", nil
	}
	return load(ctx)
}

// InviteCookie carries an opened invitation's code to the account's
// creation (a base name, as package cookie takes it).
const InviteCookie = "overfin-invite"

// Inviter is implemented by the feature that keeps invitations: the core
// serves their pages (/invite/{code}) and asks it about a code.
type Inviter interface {
	// Invitation says whether code opens an invitation that still works,
	// and, with an identity provider that makes them, its sign-up link
	// there ("" otherwise).
	Invitation(ctx context.Context, h Host, code string) (ok bool, signUp string, err error)
	// Hold takes a use of the invitation code opens, for someone
	// registering with Overfin's own sign-in: it counts as used from now
	// on, until their account is set up with the hold (Held gives it
	// then) and makes it the account's, or until the hold lapses.
	// hold is "" when the invitation no longer works.
	Hold(ctx context.Context, h Host, code string, until time.Time) (hold string, err error)
	// Release gives back the use held for a registration that wasn't made.
	Release(ctx context.Context, h Host, hold string) error
	// Keep holds a registration's use until a later time, once its
	// address is confirmed: someone who confirmed late still sets up the
	// account the invitation shapes. It never shortens a hold.
	Keep(ctx context.Context, h Host, hold string, until time.Time) error
}
