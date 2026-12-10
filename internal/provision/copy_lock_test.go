package provision

import (
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/personal"
	"github.com/overfin/server/internal/store"
)

// A history copied into an account, from a slow old server: newcomers'
// accounts are made meanwhile, not held up for its length.
func TestCopyIntoDoesNotHoldSignUps(t *testing.T) {
	ctx := context.Background()
	p, _, from := copySetup(t, "")
	acct, owner, err := p.Create(ctx, identity.Identity{Subject: "me"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	slow := func(c context.Context, jf *personal.Server, a personal.Auth, u string) ([]store.Personal, int, error) {
		close(started)
		<-release
		return nil, 0, nil
	}
	copied := make(chan error, 1)
	go func() { copied <- p.CopyInto(ctx, "me", acct.ID, owner, from, "alice", alicePass, slow) }()
	<-started
	done := make(chan error, 1)
	go func() { _, _, err := p.Create(ctx, identity.Identity{Subject: "newcomer"}, nil); done <- err }()
	waited := false
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("newcomer: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("a newcomer's account waits on someone's history copy")
		waited = true
	}
	close(release)
	if err := <-copied; err != nil {
		t.Errorf("copy: %v", err)
	}
	if waited {
		<-done
	}
}
