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
		{name: "renewal ahead", oldAt: 88_000, start: 92_000, reports: []int64{88_500}, resume: 88_500},
		{name: "renewal ahead, to the end", oldAt: 88_000, start: 92_000, reports: []int64{88_500}, toEnd: true, played: true, count: 1},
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
			pb.replacedBy(old, nw)
			replacedWait(t, st, prof, film, func(p store.Personal) bool { return p.Played || p.PositionMs > 0 })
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
