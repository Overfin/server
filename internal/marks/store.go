package marks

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
	AllCopySegments(ctx context.Context) (map[store.Version]string, error)
	FileMarks(ctx context.Context) (map[string]store.FileMark, error)
	ItemRanks(ctx context.Context) (map[string]int, error)
	MarkItems(ctx context.Context) (map[string]store.MarkItem, error)
	MarksFailed(ctx context.Context, fingerprint string, basis string, at time.Time) error
	ProbedVersions(ctx context.Context) (map[store.Version]string, error)
	PutFileMarks(ctx context.Context, fingerprint string, basis string, segments []wire.CopySegment, versions []store.Version, at time.Time) error
	PutVersionMarks(ctx context.Context, segments string, versions []store.Version) error
}
