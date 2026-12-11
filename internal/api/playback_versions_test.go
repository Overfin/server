package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"

	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/store"
)

// versionStream is a playback of another version of the film on the paired
// server: its own copy, its own length.
func versionStream(acct, prof, film string, n byte, copyID string, durationMs int64) *playback.Stream {
	return &playback.Stream{AccountID: acct, ProfileID: prof, SessionID: "sess",
		Remote: playback.NewRemote("pb", film, wire.Copy{ID: copyID, DurationMs: durationMs},
			msfp.RemotePlayback{ID: "play_" + strings.Repeat(string('a'+n), 26)})}
}

// Versions of one title are one playback: a switch to another version just
// past the mark is watched once; one past its own mark isn't counted again
// by the next, whose mark falls later.
func TestVersionSwitchCountsOnce(t *testing.T) {
	for _, tc := range []struct {
		name         string
		oldAt, start int64
		newLength    int64
		count        int
	}{
		{name: "switch past the mark", oldAt: 89_000, start: 92_000, newLength: 100_000, count: 1},
		{name: "old past its mark, the new one's later", oldAt: 95_000, start: 95_000, newLength: 110_000, count: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pb, st, acct, prof, film := replacedSetup(t)
			now := time.Now()
			old := versionStream(acct, prof, film, 0, "v1080", 100_000)
			pb.Tickets.Add(old, 0, now)
			pb.Tickets.Progress(old, tc.oldAt*10_000, false, now)
			nw := versionStream(acct, prof, film, 1, "v2160", tc.newLength)
			pb.Tickets.Add(nw, tc.start*10_000, now)
			pb.replacedBy(context.Background(), old, nw, false)
			time.Sleep(200 * time.Millisecond) // old's stop written first
			pb.Tickets.Progress(nw, tc.newLength*10_000, false, now)
			pb.end(nw, "stopped", "")
			time.Sleep(300 * time.Millisecond)
			states, _ := st.PersonalStates(context.Background(), prof, []string{film})
			if got := states[film]; !got.Played || got.PlayCount != tc.count {
				t.Errorf("%+v, want watched, counted %d", got, tc.count)
			}
		})
	}
}

// A renewal after the server ended its playback by time (paused too long):
// one playback with it, from where the viewer was, not from where the
// buffer ends (past the mark, it would never be counted).
func TestRenewalAfterItLapsed(t *testing.T) {
	pb, st, acct, prof, film := replacedSetup(t)
	now := time.Now()
	old := replacedStream(acct, prof, film, 0)
	pb.Tickets.Add(old, 0, now)
	pb.Tickets.Progress(old, 88_000*10_000, false, now)
	pb.end(old, "expired", "")
	replacedWait(t, st, prof, film, func(p store.Personal) bool { return p.PositionMs > 0 })
	nw := replacedStream(acct, prof, film, 1)
	pb.Tickets.Add(nw, 92_000*10_000, now) // the buffer's end
	lapsed := pb.Tickets.Lapsed(old.ID, prof, now)
	if lapsed == nil {
		t.Fatal("the lapsed playback isn't found")
	}
	pb.inherit(context.Background(), lapsed, nw, true)
	if snap := pb.Tickets.Snapshot(nw); snap.PositionTicks != 88_000*10_000 {
		t.Errorf("stands at %d, not where the viewer was", snap.PositionTicks/10_000)
	}
	pb.Tickets.Progress(nw, 100_000*10_000, false, now)
	pb.end(nw, "stopped", "")
	time.Sleep(300 * time.Millisecond)
	states, _ := st.PersonalStates(context.Background(), prof, []string{film})
	if got := states[film]; !got.Played || got.PlayCount != 1 {
		t.Errorf("%+v, want watched once", got)
	}
	// Ended otherwise (stopped by the player), it isn't one.
	stopped := replacedStream(acct, prof, film, 2)
	pb.Tickets.Add(stopped, 0, now)
	pb.end(stopped, "stopped", "")
	if pb.Tickets.Lapsed(stopped.ID, prof, now) != nil {
		t.Error("a stopped playback taken for a lapsed one")
	}
}
