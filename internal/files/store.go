package files

import (
	"context"
	"time"

	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	PreviewFileOf(ctx context.Context, itemID string, sourceID string) (f store.PreviewFile, ok bool, err error)
	SetPreviewFile(ctx context.Context, f store.PreviewFile, now time.Time) error
}
