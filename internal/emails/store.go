package emails

import (
	"context"

	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	Branding(ctx context.Context) (store.Branding, error)
	BrandingFileOf(ctx context.Context, kind string) (f store.BrandingFile, ok bool, err error)
}
