package ratings

import (
	"context"
	"time"

	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	// StampTMDB is store.Store's: taken before the TMDB source (rule 80).
	StampTMDB(ctx context.Context) context.Context
	PurgeRatings(ctx context.Context, before time.Time) error
	SetRatingScales(ctx context.Context, kind string, scales map[string][]store.RatingLevel) error
	SetTitleRatings(ctx context.Context, t store.RatedTitle, ratings map[string][]string, released string, atHome string, at time.Time) error
	TitlesToRate(ctx context.Context, before time.Time, pendingBefore time.Time, today string, limit int) ([]store.RatedTitle, error)
}
