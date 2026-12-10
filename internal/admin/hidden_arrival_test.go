package admin

import (
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// A wish its profile can no longer see counts for nothing while it waits
// (uncountHiddenWishes). When the title arrives anyway (another profile's
// wish, or the operator), ArriveWish turns the hidden wish into an arrival,
// which wishFacts counted as a request for keptDays: the hidden wish
// counted once it stopped waiting.
func TestHiddenWishUncountedOnceArrived(t *testing.T) {
	ctx := context.Background()
	p, _, db, _ := signedInPanel(t)
	_, bob, _ := db.CreateAccount(ctx, "subject-bob", store.NewOwner{Name: "Bob"})
	db.AddWish(ctx, bob.ID, "movie/tmdb/3")
	p.VisibleWishes = func(_ context.Context, all []store.Wish) ([]store.Wish, error) {
		var out []store.Wish
		for _, w := range all {
			if w.Title != "movie/tmdb/3" {
				out = append(out, w)
			}
		}
		return out, nil
	}
	count := func() int {
		f, err := db.ValuationFacts(ctx, time.Now(), nil, 30)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.uncountHiddenWishes(ctx, f); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range f.Requests {
			if r.Title == "movie/tmdb/3" {
				n++
			}
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("hidden wish counted while waiting: %d", n)
	}
	if _, err := db.ArriveWish(ctx, "movie/tmdb/3"); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Errorf("the hidden wish counts as a request once arrived: %d", n)
	}
}
