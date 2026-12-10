package provision

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/overfin/server/internal/identity"
)

// A creation the hooks refuse (no invitation, say) makes no account, and
// doesn't count against the new accounts' rate: ten refused visitors
// don't leave the next, invited one rate limited.
func TestRefusedCreationsDontCount(t *testing.T) {
	p := setup(t, "")
	ctx := context.Background()
	refuse := &Hooks{Before: func(context.Context) error { return errors.New("invitation required") }}
	for i := 0; i < burst; i++ {
		id := identity.Identity{Subject: fmt.Sprintf("uninvited-%d", i)}
		if _, _, err := p.Create(ctx, id, refuse); err == nil || errors.Is(err, ErrRateLimited) {
			t.Fatalf("refused visitor %d: %v", i, err)
		}
	}
	if _, _, err := p.Create(ctx, identity.Identity{Subject: "invited"}, nil); err != nil {
		t.Fatalf("invited visitor after %d refusals (no account made): %v", burst, err)
	}
}
