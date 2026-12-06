package pin

import (
	"context"
	"time"

	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	PIN(ctx context.Context, accountID string, profileID string) (*store.PINState, error)
	RecordPIN(ctx context.Context, profileID string, failures int, failedAt time.Time, lockedUntil time.Time) error
}
