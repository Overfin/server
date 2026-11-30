package valuation

import (
	"math"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// Audience counts an account once it has watched half a view (faded, as
// watch time): a 2-minute glance gives none.
func TestAudienceNotAGlance(t *testing.T) {
	f := facts(3, film("1"), film("2"), film("3"))
	watched(f, "p1", "movie/tmdb/1", 0, 120_000) // 2 minutes of 100
	watched(f, "p2", "movie/tmdb/2", 0, 3_000_000)
	watched(f, "p3", "movie/tmdb/3", 1, 0)
	m := Measure(f, now)
	glance, half, whole := parts(t, m, "movie/tmdb/1"), parts(t, m, "movie/tmdb/2"), parts(t, m, "movie/tmdb/3")
	if glance[Audience] != 0 || !(glance[WatchTime] > 0) {
		t.Errorf("a glance: %v", glance)
	}
	if !(half[Audience] > 0) || half[Audience] != whole[Audience] {
		t.Errorf("half a view %v, a whole one %v", half, whole)
	}
	// Half a view a year ago is a quarter now: no longer an audience.
	f = facts(2, film("1"), film("2"))
	watched(f, "p1", "movie/tmdb/1", 1, 0)
	f.Viewings = append(f.Viewings, store.Viewing{ProfileID: "p2", Title: "movie/tmdb/2", PositionMs: 3_000_000,
		LastPlayed: now.Add(-365 * 24 * time.Hour)})
	if old := parts(t, Measure(f, now), "movie/tmdb/2"); old[Audience] != 0 {
		t.Errorf("half a view a year ago: %v", old)
	}
}

// Watch time fades by half in a year, once capped: the cap means three
// views, the latest ones.
func TestViewsCappedThenFaded(t *testing.T) {
	if got := fading(now, now.Add(-365*24*time.Hour)); math.Abs(got-0.5) > 1e-9 {
		t.Errorf("a year-old view weighs %v", got)
	}
	if got := fading(now, now.Add(time.Hour)); got != 1 {
		t.Errorf("a view to come weighs %v", got)
	}
	for _, c := range []struct {
		ws   []watch
		want float64
	}{
		{[]watch{{n: 1, fade: 0.5}}, 0.5},                  // a year ago: half
		{[]watch{{n: 40, fade: 1}}, 3},                     // the cap: three views
		{[]watch{{n: 40, fade: 0.5}}, 1.5},                 // three views a year ago, faded once capped
		{[]watch{{n: 2, fade: 0.5}, {n: 2, fade: 1}}, 2.5}, // the latest first: 2 now, 1 of a year ago
	} {
		if got := viewsOf(c.ws); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%+v: %v views, want %v", c.ws, got, c.want)
		}
	}
	// Measured: a film watched once a year ago weighs as half a film
	// watched once now, as two people's halves do.
	f := facts(3, film("1"), film("2"), film("3"))
	f.Viewings = append(f.Viewings, store.Viewing{ProfileID: "p1", Title: "movie/tmdb/1", PlayCount: 1, Played: true,
		LastPlayed: now.Add(-365 * 24 * time.Hour)})
	watched(f, "p2", "movie/tmdb/2", 0, 3_000_000)
	watched(f, "p3", "movie/tmdb/3", 1, 0)
	m := Measure(f, now)
	if old, half, whole := parts(t, m, "movie/tmdb/1")[WatchTime], parts(t, m, "movie/tmdb/2")[WatchTime],
		parts(t, m, "movie/tmdb/3")[WatchTime]; old != half || !(whole > old) {
		t.Errorf("a year ago %v, half now %v, whole now %v", old, half, whole)
	}
}
