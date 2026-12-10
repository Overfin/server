package playback

import (
	"testing"
	"time"
)

// A playback still starting, or not yet answered, isn't the one a
// session restores: its view isn't there yet. The one it replaces is,
// until then.
func TestLatestSkipsStarting(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Unix(1_000_000, 0)
	old := &Stream{AccountID: "a", ProfileID: "p", SessionID: "s"}
	tk.Admit(old, 0, now, Limits{}, "")
	tk.Begin(old, nil, nil, now)
	tk.SetView(old, "old's")
	starting := &Stream{AccountID: "a", ProfileID: "p", SessionID: "s"}
	tk.Admit(starting, 0, now.Add(time.Second), Limits{Replaces: old}, "")
	if got, ok := tk.Latest("s", "p", now.Add(2*time.Second)); !ok || got != old {
		t.Fatalf("while the new one starts: %+v %v", got, ok)
	}
	tk.Begin(starting, nil, nil, now.Add(2*time.Second))
	if got, _ := tk.Latest("s", "p", now.Add(3*time.Second)); got != old {
		t.Fatalf("begun, not yet answered: %+v", got)
	}
	tk.SetView(starting, "new's")
	if got, _ := tk.Latest("s", "p", now.Add(3*time.Second)); got != starting {
		t.Fatalf("answered: %+v", got)
	}
}
