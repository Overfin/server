package provision

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/overfin/server/internal/identity"
)

// A person removed while their first sign-in waited for the creation
// lock gets no account: the removal ran under it (Excluding), and the
// creation asks whether they're still there (Hooks.Present) once it holds
// it.
func TestRemovedBeforeCreation(t *testing.T) {
	p := setup(t, "")
	ctx := context.Background()
	id := identity.Identity{Subject: "u1"}
	removed := false
	hooks := &Hooks{Present: func(context.Context) error {
		if removed {
			return ErrNotAllowed
		}
		return nil
	}}
	inside, done := make(chan struct{}), make(chan error, 1)
	go p.Excluding(func() error {
		close(inside)
		time.Sleep(50 * time.Millisecond) // the sign-in arrives meanwhile
		removed = true
		return nil
	})
	<-inside
	go func() {
		_, _, err := p.Ensure(ctx, id, hooks)
		done <- err
	}()
	if err := <-done; !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("creation: %v", err)
	}
	if _, _, err := p.Find(ctx, id); !errors.Is(err, ErrNoAccount) {
		t.Errorf("an account made: %v", err)
	}
}
