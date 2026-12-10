package provision

import (
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/personal"
	"github.com/overfin/server/internal/store"
)

// A new account's copy waiting for another copy to end holds up nobody
// else's sign-up.
func TestCopyInWaitingHoldsNoSignUp(t *testing.T) {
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
	go p.CopyInto(ctx, "me", acct.ID, owner, from, "alice", alicePass, slow)
	<-started
	// Someone else signing up with a history copy: takes mu, then waits for copying.
	go p.CopyIn(ctx, identity.Identity{Subject: "bob"}, from, "bob", "x", history, nil)
	time.Sleep(200 * time.Millisecond)
	done := make(chan error, 1)
	go func() { _, _, err := p.Create(ctx, identity.Identity{Subject: "newcomer"}, nil); done <- err }()
	waited := false
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("a newcomer waits behind a copy waiting for another")
		waited = true
	}
	close(release)
	if waited {
		<-done
	}
}
