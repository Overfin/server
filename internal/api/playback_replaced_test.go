package api

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"

	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/provision"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

func replacedSetup(t *testing.T) (Playback, *store.Store, string, string, string) {
	ctx := context.Background()
	box, _ := seal.New(make([]byte, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	acct, _, err := st.CreateAccount(ctx, "sub", store.NewOwner{Name: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	profiles, _ := st.Profiles(ctx, acct.ID)
	key, _ := hex.DecodeString(strings.Repeat("ab", 32))
	peer := msfp.PeerRecord{ID: "pb", Key: key, Name: "B", Address: "https://b.example.org", State: msfp.Paired,
		Inbound: msfp.InboundYes, Wants: []msfp.WantedLibrary{{ID: "L", Name: "Films", Wanted: true}}}
	film := "movie/tmdb/603"
	if err := st.MSFP().Update(ctx, func(tx msfp.Tx) error {
		if err := tx.PutPeer(peer); err != nil {
			return err
		}
		return tx.PutPeerTitles(peer.ID, 1, []msfp.Title{&msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: film, Kind: "movie",
			Libraries: []string{"L"}}}})
	}); err != nil {
		t.Fatal(err)
	}
	pb := Playback{Library: Library{Provisioner: &provision.Provisioner{Store: st}}, Tickets: playback.NewTickets(time.Hour)}
	return pb, st, acct.ID, profiles[0].ID, film
}

func replacedStream(acct, prof, film string, n byte) *playback.Stream {
	return &playback.Stream{AccountID: acct, ProfileID: prof, SessionID: "sess",
		Remote: playback.NewRemote("pb", film, wire.Copy{DurationMs: 100_000}, msfp.RemotePlayback{ID: "play_" + strings.Repeat(string('a'+n), 26)})}
}

func replacedWait(t *testing.T, st *store.Store, prof, film string, cond func(store.Personal) bool) store.Personal {
	var p store.Personal
	for i := 0; i < 100; i++ {
		states, _ := st.PersonalStates(context.Background(), prof, []string{film})
		p = states[film]
		if cond(p) {
			return p
		}
		time.Sleep(20 * time.Millisecond)
	}
	return p
}

// A play replacing another of the same title: the two count as one
// playback, watched once (watched from 90%).
func TestReplacedCountsOnce(t *testing.T) {
	for _, tc := range []struct {
		name         string
		oldAt, start int64   // the old one's last report; the new one's start
		renewed      bool    // a renewal, from where the buffer ends
		reports      []int64 // the new one's, before it plays to the end
		toEnd        bool
		played       bool
		count        int
		resume       int64
	}{
		// A switch just past the mark, before the old one's next report.
		{name: "switch past the mark", oldAt: 89_000, start: 92_000, toEnd: true, played: true, count: 1},
		// A renewal starting where the buffer ends, ahead of the viewer:
		// not watched yet, then once.
		{name: "renewal ahead", oldAt: 88_000, start: 92_000, renewed: true, reports: []int64{88_500}, resume: 88_500},
		{name: "renewal ahead, to the end", oldAt: 88_000, start: 92_000, renewed: true, reports: []int64{88_500}, toEnd: true, played: true, count: 1},
		// A switch just past the mark, the new one ended before its first
		// report: where it started is where the viewer was.
		{name: "switch past the mark, ended at once", oldAt: 89_000, start: 92_000, played: true, count: 1},
		// The old one past the mark counts itself; the new one not again.
		{name: "old past the mark", oldAt: 95_000, start: 95_000, toEnd: true, played: true, count: 1},
		// From the start: the old one's place kept.
		{name: "from the start", oldAt: 89_000, start: 0, resume: 89_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pb, st, acct, prof, film := replacedSetup(t)
			now := time.Now()
			old := replacedStream(acct, prof, film, 0)
			pb.Tickets.Add(old, 0, now)
			pb.Tickets.Progress(old, tc.oldAt*10_000, false, now)
			nw := replacedStream(acct, prof, film, 1)
			pb.Tickets.Add(nw, tc.start*10_000, now)
			pb.replacedBy(context.Background(), old, nw, tc.renewed)
			replacedWait(t, st, prof, film, func(p store.Personal) bool { return p.Played || p.PositionMs > 0 })
			if tc.name == "switch past the mark, ended at once" {
				time.Sleep(200 * time.Millisecond) // old's stop written first
				pb.end(nw, "expired", "")
			}
			for _, at := range tc.reports {
				pb.Tickets.Progress(nw, at*10_000, false, now)
				pb.progressed(context.Background(), nw, at)
			}
			if tc.toEnd {
				pb.Tickets.Progress(nw, 100_000*10_000, false, now)
				pb.end(nw, "stopped", "")
			}
			time.Sleep(300 * time.Millisecond)
			states, _ := st.PersonalStates(context.Background(), prof, []string{film})
			got := states[film]
			if got.Played != tc.played || got.PlayCount != tc.count || got.PositionMs != tc.resume {
				t.Errorf("%+v, want played %v, count %d, resume at %d", got, tc.played, tc.count, tc.resume)
			}
		})
	}
}

// A progress report found live just before a stop, its write coming after
// the stop's (which runs in the background): the stop's stands.
func TestProgressAfterStopKeepsTheStop(t *testing.T) {
	pb, st, acct, prof, film := replacedSetup(t)
	now := time.Now()
	s := replacedStream(acct, prof, film, 0)
	pb.Tickets.Add(s, 0, now)
	if !pb.Tickets.Progress(s, 85_000*10_000, false, now) { // the report, found live
		t.Fatal("progress refused")
	}
	pb.Tickets.Progress(s, 99_000*10_000, false, now) // the stop, at 99%
	pb.end(s, "stopped", "")
	replacedWait(t, st, prof, film, func(p store.Personal) bool { return p.Played })
	pb.progressed(context.Background(), s, 85_000) // the report's write, late
	states, _ := st.PersonalStates(context.Background(), prof, []string{film})
	if got := states[film]; !got.Played || got.PositionMs != 0 {
		t.Errorf("%+v: a finished title back in Continue Watching", got)
	}
}

// A renewal starts where the buffer ends, ahead of the viewer: until its
// first report it stands where the one it replaced was. Ended before one,
// or replaced again (a track switch at once), it isn't watched there.
func TestRenewalBeforeItsFirstReport(t *testing.T) {
	for _, then := range []string{"lapses", "switched", "switched, to the end"} {
		t.Run(then, func(t *testing.T) {
			pb, st, acct, prof, film := replacedSetup(t)
			now := time.Now()
			a := replacedStream(acct, prof, film, 0)
			pb.Tickets.Add(a, 0, now)
			pb.Tickets.Progress(a, 88_000*10_000, false, now)
			b := replacedStream(acct, prof, film, 1)
			pb.Tickets.Add(b, 92_000*10_000, now) // the buffer's end
			pb.replacedBy(context.Background(), a, b, true)
			replacedWait(t, st, prof, film, func(p store.Personal) bool { return p.PositionMs > 0 })
			want := store.Personal{PositionMs: 88_000}
			if then == "lapses" {
				pb.end(b, "expired", "")
			} else {
				c := replacedStream(acct, prof, film, 2)
				pb.Tickets.Add(c, 88_500*10_000, now) // where the viewer is
				pb.replacedBy(context.Background(), b, c, false)
				if then == "switched, to the end" {
					time.Sleep(200 * time.Millisecond) // b's stop written, as minutes of watching would
					pb.Tickets.Progress(c, 100_000*10_000, false, now)
					pb.end(c, "stopped", "")
					want = store.Personal{Played: true, PlayCount: 1}
				}
			}
			time.Sleep(300 * time.Millisecond)
			states, _ := st.PersonalStates(context.Background(), prof, []string{film})
			got := states[film]
			if got.Played != want.Played || got.PlayCount != want.PlayCount || got.PositionMs != want.PositionMs {
				t.Errorf("%+v, want played %v, count %d, resume at %d", got, want.Played, want.PlayCount, want.PositionMs)
			}
		})
	}
}
