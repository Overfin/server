package tmdb

import (
	"testing"
	"time"
)

// Half past midnight in Paris is still the day before in UTC: the day
// titles are read for doesn't move with the server's time zone.
func TestDayIsUTC(t *testing.T) {
	paris := time.FixedZone("Paris", 3600)
	if got := Day(time.Date(2026, 11, 29, 0, 30, 0, 0, paris)); got != "2026-11-28" {
		t.Errorf("got %s", got)
	}
	if got := Day(time.Date(2026, 11, 29, 23, 30, 0, 0, time.FixedZone("Montreal", -5*3600))); got != "2026-11-30" {
		t.Errorf("got %s", got)
	}
}
