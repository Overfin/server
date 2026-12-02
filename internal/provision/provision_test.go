package provision

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

func setup(t *testing.T, group string) *Provisioner {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{5}, 32))
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"), box)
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
	// No Jellyfin user of its own: Overfin's one account serves everyone.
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

func TestAnonymousHasNoAccount(t *testing.T) {
	p := setup(t, "")
	if _, _, err := p.Ensure(context.Background(), identity.Identity{Anonymous: true}, nil); !errors.Is(err, ErrAnonymous) {
		t.Errorf("err = %v", err)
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
