package ratings

import (
	"context"
	"sync"
	"testing"

	"github.com/overfin/server/internal/tmdb"
)

// TMDB's token removed (store.ForgetTMDB, as the gateway does) while a
// title's ratings are on their way: they were written after the delete,
// and stayed with no token for up to 150 days (rule 80).
func TestRatingsNotKeptWhenForgotten(t *testing.T) {
	st := films(t, 3)
	ctx := context.Background()
	var mu sync.Mutex
	var current Source
	current = sourceFunc(func(int) (*tmdb.Release, error) {
		mu.Lock()
		current = nil
		mu.Unlock()
		if err := st.ForgetTMDB(ctx); err != nil {
			t.Error(err)
		}
		return &tmdb.Release{Ratings: tmdb.Ratings{"US": {"G"}}}, nil
	})
	get := func() Source { mu.Lock(); defer mu.Unlock(); return current }
	if err := NewKeeper(get, st, quiet, 0, 0).Once(ctx); err != nil {
		t.Fatal(err)
	}
	if fetched, _, _ := st.RatingProgress(ctx); fetched != 0 {
		t.Errorf("%d titles' ratings kept after the token was removed", fetched)
	}
}
