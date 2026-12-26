package playback

import (
	"testing"
	"time"
)

// How long a playback played: its reports' time apart while they said
// playing, a long silence counting maxGap at most; a playback replacing
// it (Inherit) is the same event, its time added up.
func TestWatched(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Now()
	at := func(s int) time.Time { return now.Add(time.Duration(s) * time.Second) }
	s := &Stream{AccountID: "acct_a", ProfileID: "prof_a"}
	tk.Add(s, 0, now)
	tk.Progress(s, 10, false, at(10))   // 10 s from its start
	tk.Progress(s, 20, true, at(20))    // 10 more, then paused
	tk.Progress(s, 20, true, at(80))    // paused all along: none
	tk.Progress(s, 30, false, at(90))   // resumed: none before it
	tk.Progress(s, 40, false, at(1090)) // a long silence: maxGap
	snap := tk.Snapshot(s)
	if want := 20*time.Second + maxGap; snap.Watched != want || snap.Event != s.ID {
		t.Fatalf("watched %v, event %s; want %v, %s", snap.Watched, snap.Event, want, s.ID)
	}
	next := &Stream{AccountID: "acct_a", ProfileID: "prof_a"}
	tk.Add(next, 0, at(1090))
	tk.Inherit(next, s, 1<<62, false)
	tk.Progress(next, 50, false, at(1095))
	if snap := tk.Snapshot(next); snap.Event != s.ID || snap.Watched != 25*time.Second+maxGap {
		t.Errorf("the playback replacing it: %+v", snap)
	}
}
