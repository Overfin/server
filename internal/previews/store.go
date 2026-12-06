package previews

import (
	"context"
	"github.com/overfin/server/internal/files"
	"time"
)

// Database is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Database interface {
	files.Store // fingerprints, through files.Cache
	ForgetPreviewFiles(ctx context.Context, seen map[[2]string]bool) error
	ItemRanks(ctx context.Context) (map[string]int, error)
	PreviewFailed(ctx context.Context, fp string, now time.Time) error
	PreviewFingerprints(ctx context.Context) (map[string]bool, error)
	PreviewsFailedSince(ctx context.Context, since time.Time) (map[string]bool, error)
	UnusedPreviews(ctx context.Context, unused []string, now time.Time, cutoff time.Time) ([]string, error)
}
