package playback

import (
	"testing"
	"time"
)

// A stop's place is set as it ends: a report arriving after can't move it.
func TestStopAt(t *testing.T) {
	tk := NewTickets(time.Hour)
	now := time.Now()
	s := &Stream{AccountID: "a", ProfileID: "p", SessionID: "x"}
	tk.Add(s, 0, now)
	tk.Progress(s, 50, false, now)
	if !tk.StopAt(s, 99, "stopped", "", now) {
		t.Fatal("not stopped")
	}
	if tk.Progress(s, 85, false, now) || tk.Snapshot(s).PositionTicks != 99 {
		t.Errorf("a report after the stop moved it: %+v", tk.Snapshot(s))
	}
	if tk.StopAt(s, 10, "stopped", "", now) || tk.Snapshot(s).PositionTicks != 99 {
		t.Errorf("a second stop moved it: %+v", tk.Snapshot(s))
	}
}
