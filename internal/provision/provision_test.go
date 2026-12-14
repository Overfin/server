package provision

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

func setup(t *testing.T, group string) *Provisioner {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{5}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Provisioner{
		Store: st, RequiredGroup: group,
		LogKey: []byte("log-key"), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestFirstVisitProvisionsOnce(t *testing.T) {
	p := setup(t, "media")
	id := identity.Identity{Subject: "subject-1", Groups: []string{"media"}}
	ctx := context.Background()

	acct, prof, err := p.Ensure(ctx, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Its first profile is the owner's.
	if !prof.Owner || prof.Name != OwnerProfileName {
		t.Errorf("owner profile = %+v", prof)
	}

	// Second visit: same account.
	acct2, _, err := p.Ensure(ctx, id, nil)
	if err != nil || acct2.ID != acct.ID {
		t.Errorf("second visit: %v, %v", acct2, err)
	}
	// Another profile: none either.
	kid, err := p.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Kid", Kind: "kids"}, 0)
	if err != nil || kid.Kind != "kids" {
		t.Errorf("another profile: %+v %v", kid, err)
	}
}

func TestRequiredGroup(t *testing.T) {
	p := setup(t, "media")
	_, _, err := p.Ensure(context.Background(), identity.Identity{Subject: "s", Groups: []string{"other"}}, nil)
	if !errors.Is(err, ErrNotAllowed) {
		t.Errorf("err = %v", err)
	}
}

func TestConcurrentFirstVisits(t *testing.T) {
	p := setup(t, "")
	id := identity.Identity{Subject: "same-person"}

	var wg sync.WaitGroup
	accounts := make([]string, 5)
	for i := range accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			acct, _, err := p.Ensure(context.Background(), id, nil)
			if err != nil {
				t.Error(err)
				return
			}
			accounts[i] = acct.ID
		}()
	}
	wg.Wait()
	for _, a := range accounts {
		if a != accounts[0] {
			t.Errorf("one person, several accounts: %v", accounts)
		}
	}
}

func TestBucket(t *testing.T) {
	var b bucket
	now := time.Now()
	for i := 0; i < burst; i++ {
		if !b.allow(now) {
			t.Fatalf("request %d refused within the burst", i)
		}
	}
	if b.allow(now) {
		t.Error("burst exceeded")
	}
	if !b.allow(now.Add(interval)) {
		t.Error("no refill after one interval")
	}
}

func TestRemovedFromTheGroup(t *testing.T) {
	p := setup(t, "media")
	ctx := context.Background()
	if _, _, err := p.Ensure(ctx, identity.Identity{Subject: "s", Groups: []string{"media"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Find(ctx, identity.Identity{Subject: "s", Groups: []string{"other"}}); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("out of the group, still in: %v", err)
	}
}

func TestExpiredAccount(t *testing.T) {
	ctx := context.Background()
	p := setup(t, "")
	acct, _, err := p.Ensure(ctx, identity.Identity{Subject: "s"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Store.SetAccountExpiry(ctx, acct.ID, time.Now().Add(-time.Minute))
	if _, _, err := p.Find(ctx, identity.Identity{Subject: "s"}); !errors.Is(err, ErrExpired) {
		t.Errorf("expired account: %v", err)
	}
	_ = p.Store.SetAccountExpiry(ctx, acct.ID, time.Time{})
	if _, _, err := p.Find(ctx, identity.Identity{Subject: "s"}); err != nil {
		t.Errorf("after clearing the expiry: %v", err)
	}
}

// A new account comes back whole: with its template's limits.
func TestCreateGivesTemplate(t *testing.T) {
	ctx := context.Background()
	p := setup(t, "")
	acct, _, err := p.Create(ctx, identity.Identity{Subject: "me"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if acct.Template.ID != store.DefaultTemplate || acct.Template.MaxProfiles == 0 || acct.Template.MaxStreams == 0 {
		t.Errorf("template: %+v", acct.Template)
	}
}

// A visitor who leaves while their account is made leaves nothing of it:
// no account without what its plan was to set (an invitation's limits,
// its end of access).
func TestUndoAfterTheVisitorLeft(t *testing.T) {
	p := setup(t, "")
	id := identity.Identity{Subject: "guest"}
	ctx, cancel := context.WithCancel(context.Background())
	hooks := &Hooks{
		Plan: func() store.AccountPlan { return store.AccountPlan{Expires: time.Now().Add(24 * time.Hour)} },
		After: func(context.Context, *store.Account, *store.Profile) error {
			cancel()
			return nil
		}}
	if _, _, err := p.Ensure(ctx, id, hooks); err == nil {
		t.Fatal("no error")
	}
	if acct, _, err := p.Find(context.Background(), id); err == nil {
		t.Errorf("account %s stayed", acct.ID)
	}
}

// An account is made whole or not at all: nothing of it shows before its
// plan and the modules' say are written, and a module refusing it last
// leaves nothing, with its plan.
func TestAccountMadeWhole(t *testing.T) {
	ctx := context.Background()
	p := setup(t, "")
	tpl, err := p.Store.CreateTemplate(ctx, store.Template{Name: "Guests", MaxStreams: 1, MaxProfiles: 1})
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	refuse := true
	hooks := &Hooks{
		Plan: func() store.AccountPlan { return store.AccountPlan{Template: tpl.ID, Expires: until, Label: "guest"} },
		After: func(ctx context.Context, acct *store.Account, _ *store.Profile) error {
			if _, err := p.Store.AccountBySubject(ctx, "guest"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("the account showed before it was whole: %v", err)
			}
			if refuse {
				return errors.New("invitation ran out")
			}
			return nil
		}}
	id := identity.Identity{Subject: "guest"}
	if _, _, err := p.Create(ctx, id, hooks); err == nil {
		t.Fatal("refused, yet made")
	}
	if _, err := p.Store.AccountBySubject(ctx, "guest"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused account stayed: %v", err)
	}
	refuse = false
	acct, _, err := p.Create(ctx, id, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if acct.Template.ID != tpl.ID || acct.Label != "guest" || !acct.Expires.Equal(until) {
		t.Errorf("plan: template %s, label %q, expires %v", acct.Template.ID, acct.Label, acct.Expires)
	}
}

// A time before the bucket's last one (read before a lock was waited
// for) takes nothing away.
func TestBucketTimeBefore(t *testing.T) {
	var b bucket
	t0 := time.Now()
	b.allow(t0.Add(4 * time.Minute))
	if !b.allow(t0) {
		t.Error("refused with tokens left")
	}
	if !b.last.Equal(t0.Add(4 * time.Minute)) {
		t.Errorf("last moved back to %v", b.last)
	}
}
