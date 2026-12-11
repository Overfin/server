package provision

import (
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/personal"
	"github.com/overfin/server/internal/store"
)

// A new account made with a history copied from a slow old server: other
// newcomers' accounts are made meanwhile, not held up for its length.
func TestCopyInDoesNotHoldSignUps(t *testing.T) {
	ctx := context.Background()
	p, _, from := copySetup(t, "")
	started, release := make(chan struct{}), make(chan struct{})
	slow := func(c context.Context, jf *personal.Server, a personal.Auth, u string) ([]store.Personal, int, error) {
		close(started)
		<-release
		return history(c, jf, a, u)
	}
	copied := make(chan error, 1)
	go func() {
		_, _, err := p.CopyIn(ctx, identity.Identity{Subject: "alice"}, from, "alice", alicePass, slow, nil)
		copied <- err
	}()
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

// The same person's account made meanwhile (signing in elsewhere): the
// copy makes no second one.
func TestCopyInAfterTheAccountWasMade(t *testing.T) {
	ctx := context.Background()
	p, _, from := copySetup(t, "")
	started, release := make(chan struct{}), make(chan struct{})
	slow := func(c context.Context, jf *personal.Server, a personal.Auth, u string) ([]store.Personal, int, error) {
		close(started)
		<-release
		return history(c, jf, a, u)
	}
	copied := make(chan error, 1)
	go func() {
		_, _, err := p.CopyIn(ctx, identity.Identity{Subject: "alice"}, from, "alice", alicePass, slow, nil)
		copied <- err
	}()
	<-started
	made := make(chan error, 1)
	go func() { _, _, err := p.Create(ctx, identity.Identity{Subject: "alice"}, nil); made <- err }()
	select {
	case err := <-made:
		if err != nil {
			t.Fatal(err)
		}
		close(release)
	case <-time.After(2 * time.Second):
		close(release)
		<-made
		t.Fatal("signing in waits on the copy")
	}
	if err := <-copied; err != ErrAccountExists {
		t.Errorf("copy: %v, want ErrAccountExists", err)
	}
}
