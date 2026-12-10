package ratings

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// Ten titles TMDB always fails on, at the head of the list, don't stop
// every pass before the rest: they're left a while once failed.
func TestFailingTitlesDontStarveTheRest(t *testing.T) {
	st := films(t, 12)
	now := time.Now()
	todo, err := st.TitlesToRate(context.Background(), now.Add(-Fresh), now.Add(-Pending), now.UTC().Format("2006-01-02"), 100)
	if err != nil || len(todo) != 12 {
		t.Fatalf("%v %v", todo, err)
	}
	fail := map[int]bool{}
	for _, x := range todo[:10] {
		id, _ := strconv.Atoi(x.TMDB)
		fail[id] = true
	}
	src := &fakeSource{fail: fail, asked: map[int]int{}}
	k := NewKeeper(func() Source { return src }, st, quiet, 0, 0)
	for range 3 {
		k.Once(context.Background())
	}
	for _, x := range todo[10:] {
		if id, _ := strconv.Atoi(x.TMDB); src.asked[id] == 0 {
			t.Errorf("title %d, behind ten failing ones, never asked after 3 passes", id)
		}
	}
}
