package copies

import (
	"context"
	"github.com/overfin/server/internal/files"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	files.Store // fingerprints, through files.Cache
	CopyOf(ctx context.Context, itemID string, sourceID string) (c store.IndexedCopy, ok bool, err error)
	CopyProbeFailed(ctx context.Context, fingerprint string, now time.Time) error
	CopyProbeOf(ctx context.Context, fingerprint string) (p store.CopyProbe, ok bool, err error)
	CopyProbesFailedSince(ctx context.Context, since time.Time) (map[string]bool, error)
	CopyProbesPendingFrames(ctx context.Context) (map[string]bool, error)
	ForgetCopyProbes(ctx context.Context, before time.Time) error
	ForgetIndexedCopies(ctx context.Context, seen map[[2]string]bool) error
	ForgetKeyframes(ctx context.Context) error
	ItemRanks(ctx context.Context) (map[string]int, error)
	KeyframesRead(ctx context.Context) (map[string]bool, error)
	PutCopy(ctx context.Context, c store.IndexedCopy) error
	PutCopyProbe(ctx context.Context, p store.CopyProbe, now time.Time) error
	SetCopyLayout(ctx context.Context, itemID string, sourceID string, l *wire.PreviewLayout) error
	SetKeyframes(ctx context.Context, fingerprint string, times []int64, now time.Time) error
}
