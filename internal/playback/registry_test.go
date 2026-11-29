package playback

import (
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/jellyfin"
)

// Each playback gets a Jellyfin device of its own, freed when it ends.
func TestDevices(t *testing.T) {
	tk := NewTickets(time.Hour)
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := tk.ReserveDevice("overfin-play")
			mu.Lock()
			defer mu.Unlock()
			if seen[d] {
				t.Errorf("device %s handed out twice", d)
			}
			seen[d] = true
		}()
	}
	wg.Wait()
	if len(seen) != 20 {
		t.Fatalf("devices: %v", seen)
	}

	// A playback that didn't start gives its device back; one that ended
	// frees it too.
	tk.ReleaseDevice("overfin-play-3")
	if d := tk.ReserveDevice("overfin-play"); d != "overfin-play-3" {
		t.Errorf("after a release: %s", d)
	}
	s := &Stream{ID: "play_1", Auth: jellyfin.Auth{DeviceID: "overfin-play-5"}}
	tk.Add(s, 0, time.Now())
	tk.Remove(s, "stopped", "", time.Now())
	if d := tk.ReserveDevice("overfin-play"); d != "overfin-play-5" {
		t.Errorf("after an end: %s", d)
	}
	if d := tk.ReserveDevice("overfin-play"); d != "overfin-play-21" {
		t.Errorf("next: %s", d)
	}
}

// A ticket used from another session or by another profile finds nothing
// and keeps nothing alive: a leaked stream URL can't hold a transcode
// (rules 45 and 50).
func TestTicketElsewhere(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	tk.IdleLimit = 0 // the janitor's list only (Idle); at use time, TestIdleAtUse
	now := time.Now()
	s := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a"}
	tk.Add(s, 0, now)
	for i := 1; i <= 10; i++ {
		at := now.Add(time.Duration(i) * time.Minute)
		if _, ok := tk.ByTicket(s.Ticket, "sess_b", "prof_a", at); ok {
			t.Fatal("found from another session")
		}
		if _, ok := tk.ByTicket(s.Ticket, "sess_a", "prof_b", at); ok {
			t.Fatal("found by another profile")
		}
	}
	if idle := tk.Idle(now.Add(10*time.Minute), 2*time.Minute); len(idle) != 1 || idle[0] != s {
		t.Errorf("uses elsewhere kept the playback alive: idle %v", idle)
	}
	// Its own session's use counts.
	if got, ok := tk.ByTicket(s.Ticket, "sess_a", "prof_a", now.Add(10*time.Minute)); !ok || got != s {
		t.Fatal("not found from its own session")
	}
	if idle := tk.Idle(now.Add(11*time.Minute), 2*time.Minute); len(idle) != 0 {
		t.Errorf("its own use didn't count: idle %v", idle)
	}
}

// A paired server's viewer's playback is never idle here, however long
// unused: the MSFP engine ends it as MSFP says (a download never idles),
// and stops it here. This server's own beside it idles.
func TestPeerPlaybackNeverIdle(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Now()
	peer := &Stream{SessionID: PeerPrefix + "peer_a/play_x"}
	own := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a"}
	tk.Add(peer, 0, now)
	tk.Add(own, 0, now)
	if idle := tk.Idle(now.Add(30*time.Hour), 2*time.Minute); len(idle) != 1 || idle[0] != own {
		t.Errorf("idle: %v", idle)
	}
}

// Playbacks starting at once never get past the limits together: the
// check and the registration are one step (run with -race).
func TestAdmitAtOnce(t *testing.T) {
	const n = 20
	at := func(lim Limits, stream func(i int) *Stream) (admitted, replaced int, tk *Tickets) {
		tk = NewTickets(time.Hour)
		var mu sync.Mutex
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				gone, err := tk.Admit(stream(i), 0, time.Now(), lim, "TV")
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					admitted++
					replaced += len(gone)
				}
			}()
		}
		wg.Wait()
		return admitted, replaced, tk
	}
	own := func(i int) *Stream {
		return &Stream{AccountID: "acct_a", ProfileID: "prof_a", Auth: jellyfin.Auth{DeviceID: "d-" + strconv.Itoa(i)}}
	}

	// Refused over the limit: exactly the limit gets in.
	if got, _, tk := at(Limits{MaxStreams: 2, RefuseOverLimit: true}, own); got != 2 || len(tk.ForAccount("acct_a")) != 2 {
		t.Errorf("refusing: %d admitted, %d playing", got, len(tk.ForAccount("acct_a")))
	}
	// Replacing the oldest: all get in, the limit still holds, and each
	// is replaced once.
	if got, gone, tk := at(Limits{MaxStreams: 2}, own); got != n || gone != n-2 || len(tk.ForAccount("acct_a")) != 2 {
		t.Errorf("replacing: %d admitted, %d replaced, %d playing", got, gone, len(tk.ForAccount("acct_a")))
	}
	// A stream reserved for each of 2 profiles, 3 in all, refusing.
	two := func(i int) *Stream {
		s := own(i)
		s.ProfileID = "prof_" + strconv.Itoa(i%2)
		return s
	}
	if got, _, tk := at(Limits{MaxStreams: 3, Reserve: true, Profiles: 2, RefuseOverLimit: true}, two); got != 3 || len(tk.ForAccount("acct_a")) != 3 {
		t.Errorf("reserved: %d admitted, %d playing", got, len(tk.ForAccount("acct_a")))
	}
	// One transcode for the whole server, across accounts.
	transcode := func(i int) *Stream {
		return &Stream{AccountID: "acct_" + strconv.Itoa(i), ProfileID: "prof", Delivery: transcoding()}
	}
	if got, _, tk := at(Limits{MaxTranscodes: 1}, transcode); got != 1 || tk.Transcodes() != 1 {
		t.Errorf("transcodes: %d admitted, %d running", got, tk.Transcodes())
	}
}

// What Admit refuses, and what it replaces.
func TestAdmit(t *testing.T) {
	tk := NewTickets(time.Hour)
	now := time.Now()
	old := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Delivery: transcoding()}
	if _, err := tk.Admit(old, 0, now, Limits{MaxStreams: 1, MaxTranscodes: 1}, ""); err != nil {
		t.Fatal(err)
	}
	// Another account's transcode: every one taken.
	other := &Stream{AccountID: "acct_b", ProfileID: "prof_b", Delivery: transcoding()}
	if _, err := tk.Admit(other, 0, now, Limits{MaxStreams: 1, MaxTranscodes: 1}, ""); err != ErrServerBusy {
		t.Errorf("another account's transcode: %v", err)
	}
	// The same account's replaces its oldest, freeing its transcode.
	newer := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Delivery: transcoding()}
	gone, err := tk.Admit(newer, 0, now.Add(time.Second), Limits{MaxStreams: 1, MaxTranscodes: 1}, "TV")
	if err != nil || len(gone) != 1 || gone[0] != old {
		t.Fatalf("replacing: %v %v", gone, err)
	}
	if _, e, ok := tk.ByID(old.ID, "prof_a", now); !ok || e == nil || e.Reason != "taken-over" || e.By != "TV" {
		t.Errorf("the replaced one: %+v", e)
	}
	if _, err := tk.Admit(&Stream{AccountID: "acct_a", ProfileID: "prof_a"}, 0, now, Limits{MaxStreams: 1, RefuseOverLimit: true}, ""); err != ErrStreamLimit {
		t.Errorf("refusing: %v", err)
	}
}

// A playback that replaces another (MSFP Media playing 2.3: replaces)
// counts as it: the limits are checked as if it had ended, refusing
// nothing and taking over nothing; the old one goes on until the caller
// ends it, and counts as itself again when the new one fails. One
// of another account, ended, or being replaced already counts as any
// other.
func TestAdmitReplacing(t *testing.T) {
	tk := NewTickets(time.Hour)
	now := time.Now()
	lim := Limits{MaxStreams: 1, RefuseOverLimit: true, MaxTranscodes: 1}
	old := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Delivery: transcoding()}
	if _, err := tk.Admit(old, 0, now, lim, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Admit(&Stream{AccountID: "acct_a", ProfileID: "prof_a", Delivery: transcoding()}, 0, now, lim, ""); err != ErrStreamLimit {
		t.Fatalf("without replaces: %v", err)
	}
	with := lim
	with.Replaces = old
	first := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Delivery: transcoding()}
	gone, err := tk.Admit(first, 0, now, with, "TV")
	if err != nil || len(gone) != 0 {
		t.Fatalf("replacing: %v %v", gone, err)
	}
	if s, _, ok := tk.ByID(old.ID, "prof_a", now); !ok || s != old {
		t.Error("the old one ended before the caller ended it")
	}
	// Being replaced already: a second play naming it counts it.
	if _, err := tk.Admit(&Stream{AccountID: "acct_a", ProfileID: "prof_a"}, 0, now, with, ""); err != ErrStreamLimit {
		t.Errorf("a second play replacing it: %v", err)
	}
	// The first failed: ended, it gives the old one back, which may be
	// replaced again.
	tk.Remove(first, "stopped", "", now)
	second := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Delivery: transcoding()}
	if _, err := tk.Admit(second, 0, now, with, ""); err != nil {
		t.Fatalf("after the first failed: %v", err)
	}
	tk.Remove(old, "replaced", "", now)
	if _, e, ok := tk.ByID(old.ID, "prof_a", now); !ok || e == nil || e.Reason != "replaced" {
		t.Errorf("the replaced one: %+v", e)
	}
	// Ended, or another account's: counted as any other.
	ended := Limits{MaxStreams: 1, RefuseOverLimit: true, Replaces: old}
	if _, err := tk.Admit(&Stream{AccountID: "acct_a", ProfileID: "prof_a"}, 0, now, ended, ""); err != ErrStreamLimit {
		t.Errorf("replacing one ended: %v", err)
	}
	theirs := &Stream{AccountID: "acct_b", ProfileID: "prof_b", Delivery: transcoding()}
	if _, err := tk.Admit(theirs, 0, now, Limits{MaxTranscodes: 1}, ""); err != ErrServerBusy {
		t.Error("another account's transcode, every one taken")
	}
	b := &Stream{AccountID: "acct_b", ProfileID: "prof_b"}
	if _, err := tk.Admit(b, 0, now, Limits{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Admit(&Stream{AccountID: "acct_a", ProfileID: "prof_a", Delivery: transcoding()}, 0, now,
		Limits{MaxTranscodes: 1, Replaces: b}, ""); err != ErrServerBusy {
		t.Errorf("replacing another account's: %v", err)
	}
}

// A delivery takes a transcode slot only when it converts the video: a
// remux, and one converting the audio alone, are streams (D8, revised).
func TestDeliveryCounting(t *testing.T) {
	tk := NewTickets(time.Hour)
	now := time.Now()
	lim := Limits{MaxTranscodes: 1}
	with := func(kind string, video, audio bool) *Stream {
		return &Stream{AccountID: "acct_" + kind, ProfileID: "prof", SessionID: "sess",
			Delivery: &delivery.Started{Plan: &delivery.Plan{Kind: kind, VideoConverted: video, AudioConverted: audio}}}
	}
	video := with(delivery.KindTranscode, true, true)
	if _, err := tk.Admit(video, 0, now, lim, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Admit(with(delivery.KindTranscode, true, false), 0, now, lim, ""); err != ErrServerBusy {
		t.Errorf("a second converted picture: %v", err)
	}
	audioOnly := with(delivery.KindTranscode, false, true)
	for _, s := range []*Stream{with(delivery.KindRemux, false, false), audioOnly, with(delivery.KindFile, false, false)} {
		if _, err := tk.Admit(s, 0, now, lim, ""); err != nil {
			t.Errorf("%s: %v", s.Delivery.Plan.Kind, err)
		}
	}
	if n := tk.Transcodes(); n != 1 {
		t.Errorf("transcodes: %d", n)
	}
	if m := tk.Method(audioOnly); m != "transcode" {
		t.Errorf("audio only: method %s", m)
	}
	for _, l := range tk.Live(now) {
		if l.Transcodes != (l.Stream == video) {
			t.Errorf("live: %s transcodes %v", l.Stream.Delivery.Plan.Kind, l.Transcodes)
		}
	}
}

func TestRegistry(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Now()
	old := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", ItemID: item}
	tk.Add(old, 0, now)
	newer := &Stream{AccountID: "acct_a", ProfileID: "prof_b", ItemID: item}
	tk.Add(newer, 0, now.Add(time.Second))

	if len(old.Ticket) < 32 || !strings.HasPrefix(old.ID, "play_") {
		t.Errorf("ticket %q, id %q", old.Ticket, old.ID)
	}
	if got, ok := tk.ByTicket(old.Ticket, "sess_a", "prof_a", now); !ok || got != old {
		t.Error("ticket not found")
	}
	if _, _, ok := tk.ByID(old.ID, "prof_b", now); ok {
		t.Error("another profile found the playback")
	}
	if list := tk.ForAccount("acct_a"); len(list) != 2 || list[0] != old {
		t.Errorf("ForAccount: oldest first expected, got %v", list)
	}

	// Taken over: the ticket stops working, and the reason is remembered.
	if !tk.Remove(old, "taken-over", "Living room TV", now) {
		t.Fatal("Remove failed")
	}
	if tk.Remove(old, "stopped", "", now) {
		t.Error("a playback was removed twice")
	}
	if _, ok := tk.ByTicket(old.Ticket, "sess_a", "prof_a", now); ok {
		t.Error("an ended playback's ticket still works")
	}
	if _, e, ok := tk.ByID(old.ID, "prof_a", now); !ok || e == nil || e.Reason != "taken-over" || e.By != "Living room TV" {
		t.Errorf("ended: %+v", e)
	}

	// Idle detection: activity through the ticket or progress counts.
	later := now.Add(3 * time.Minute)
	if idle := tk.Idle(later, 2*time.Minute); len(idle) != 1 || idle[0] != newer {
		t.Errorf("idle: %v", idle)
	}
	tk.Progress(newer, 600_000_000, true, later)
	if idle := tk.Idle(later, 2*time.Minute); len(idle) != 0 {
		t.Errorf("a reporting playback was idle")
	}
	if snap := tk.Snapshot(newer); snap.PositionTicks != 600_000_000 || !snap.Paused {
		t.Errorf("snapshot: %+v", snap)
	}
}

// transcoding is a delivery that converts the picture: it takes a
// transcode slot.
func transcoding() *delivery.Started {
	return &delivery.Started{Plan: &delivery.Plan{Kind: delivery.KindTranscode, VideoConverted: true}}
}

const item = "0123456789abcdef0123456789abcdef"

// A takeover ends the other device's playback only once the new one has
// started (Begin): while it starts, the old one plays on, counted as the
// new one's; when the new one fails, the old one counts as itself again
// (rule 49).
func TestTakeoverOnceStarted(t *testing.T) {
	tk := NewTickets(time.Hour)
	now := time.Now()
	lim := Limits{MaxStreams: 1}
	tv := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Device: "TV"}
	if _, err := tk.Admit(tv, 0, now, lim, "TV"); err != nil {
		t.Fatal(err)
	}
	if taken, gone := tk.Begin(tv, nil, nil, now); gone != nil || len(taken) != 0 {
		t.Fatalf("the TV began: %v %+v", taken, gone)
	}
	phone := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Device: "Phone"}
	if ended, err := tk.Admit(phone, 0, now, lim, "Phone"); err != nil || len(ended) != 0 {
		t.Fatalf("the phone: %v %v", ended, err)
	}
	if s, _, ok := tk.ByID(tv.ID, "prof_a", now); !ok || s != tv {
		t.Fatal("the TV stopped before the phone started")
	}
	// The phone's start refused: the TV goes on, and counts as itself.
	tk.Remove(phone, "stopped", "", now)
	if s, _, ok := tk.ByID(tv.ID, "prof_a", now); !ok || s != tv {
		t.Fatal("the TV ended with the phone's failed start")
	}
	if _, err := tk.Admit(&Stream{AccountID: "acct_a", ProfileID: "prof_a"}, 0, now, Limits{MaxStreams: 1, RefuseOverLimit: true}, ""); err != ErrStreamLimit {
		t.Errorf("the TV no longer counted: %v", err)
	}
	// Another try that starts: the TV ends then, taken over by it.
	laptop := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Device: "Laptop"}
	if _, err := tk.Admit(laptop, 0, now, lim, "Laptop"); err != nil {
		t.Fatal(err)
	}
	taken, gone := tk.Begin(laptop, nil, nil, now)
	if gone != nil || len(taken) != 1 || taken[0] != tv {
		t.Fatalf("the laptop began: %v %+v", taken, gone)
	}
	if _, e, ok := tk.ByID(tv.ID, "prof_a", now); !ok || e == nil || e.Reason != "taken-over" || e.By != "Laptop" {
		t.Errorf("the TV: %+v", e)
	}
}

// A playback that ends while it starts (stopped by an administrator,
// signed out, taken over in turn) never begins: Begin says why, for its
// caller to stop what was made. Taken over while starting, it ends at
// once (it plays nothing yet), and what it was taking over is the new
// one's.
func TestEndedWhileStarting(t *testing.T) {
	tk := NewTickets(time.Hour)
	now := time.Now()
	lim := Limits{MaxStreams: 1}
	starting := &Stream{AccountID: "acct_a", ProfileID: "prof_a"}
	tk.Admit(starting, 0, now, lim, "")
	tk.Remove(starting, "ended-by-admin", "", now)
	if taken, gone := tk.Begin(starting, transcoding(), nil, now); gone == nil || gone.Reason != "ended-by-admin" || len(taken) != 0 {
		t.Errorf("ended by an administrator: %v %+v", taken, gone)
	}

	tv := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Device: "TV"}
	tk.Admit(tv, 0, now, lim, "TV")
	tk.Begin(tv, nil, nil, now)
	phone := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Device: "Phone"}
	tk.Admit(phone, 0, now, lim, "Phone")
	// A third device while the phone starts: the phone ends now.
	laptop := &Stream{AccountID: "acct_a", ProfileID: "prof_a", Device: "Laptop"}
	ended, err := tk.Admit(laptop, 0, now.Add(time.Second), lim, "Laptop")
	if err != nil || len(ended) != 1 || ended[0] != phone {
		t.Fatalf("the laptop: %v %v", ended, err)
	}
	if taken, gone := tk.Begin(phone, transcoding(), nil, now); gone == nil || gone.Reason != "taken-over" || gone.By != "Laptop" || len(taken) != 0 {
		t.Errorf("the phone began: %v %+v", taken, gone)
	}
	if s, _, ok := tk.ByID(tv.ID, "prof_a", now); !ok || s != tv {
		t.Error("the TV ended before the laptop started")
	}
	if taken, gone := tk.Begin(laptop, nil, nil, now); gone != nil || len(taken) != 1 || taken[0] != tv {
		t.Errorf("the laptop began: %v %+v", taken, gone)
	}
	if n := len(tk.ForAccount("acct_a")); n != 1 {
		t.Errorf("%d playing, want 1", n)
	}
}

// A playback idle past the idle limit is over at once, not only once the
// janitor has passed: its ticket refused, its ID answered expired, a
// late touch reviving nothing, and the account's limit free of it (rule
// 45).
func TestIdleAtUse(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	tk.IdleLimit = 2 * time.Minute
	now := time.Now()
	s := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a"}
	tk.Add(s, 0, now)
	if _, ok := tk.ByTicket(s.Ticket, "sess_a", "prof_a", now.Add(time.Minute)); !ok {
		t.Fatal("refused while in use")
	}
	late := now.Add(3*time.Minute + time.Second)
	tk.Touch(s, late)
	if _, ok := tk.ByTicket(s.Ticket, "sess_a", "prof_a", late); ok {
		t.Error("an idle playback's ticket worked")
	}
	if got, e, ok := tk.ByID(s.ID, "prof_a", late); !ok || got != nil || e == nil || e.Reason != "expired" {
		t.Errorf("by its ID: %v %+v %v", got, e, ok)
	}
	if _, err := tk.Admit(&Stream{AccountID: "acct_a", ProfileID: "prof_a"}, 0, late, Limits{MaxStreams: 1, RefuseOverLimit: true}, ""); err != nil {
		t.Errorf("the idle one still counted: %v", err)
	}
	// Past its maximum age: the same, however recently in use.
	old := &Stream{AccountID: "acct_b", ProfileID: "prof_b", SessionID: "sess_b"}
	tk.Add(old, 0, now)
	day := now.Add(24*time.Hour + time.Second)
	tk.Touch(old, day.Add(-time.Minute))
	if _, e, ok := tk.ByID(old.ID, "prof_b", day); !ok || e == nil || e.Reason != "expired" {
		t.Errorf("past its age: %+v %v", e, ok)
	}
}

// A paused player goes on reporting, paused: its playback lives on past
// the idle limit, until it has been paused for the pause limit; then it
// is over, at the janitor's pass and at use time alike. A player gone
// silent, paused or not, is over at the idle limit as before; a resume
// starts the pause limit over.
func TestPauseLimit(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	tk.IdleLimit = 2 * time.Minute
	if tk.PauseLimit != 15*time.Minute {
		t.Fatalf("pause limit: %v", tk.PauseLimit)
	}
	now := time.Now()
	paused := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a"}
	silent := &Stream{AccountID: "acct_b", ProfileID: "prof_b", SessionID: "sess_b"}
	tk.Add(paused, 0, now)
	tk.Add(silent, 0, now)
	tk.Progress(paused, 600_000_000, false, now.Add(10*time.Second))
	tk.Progress(silent, 600_000_000, true, now.Add(10*time.Second))
	pausedAt := now.Add(20 * time.Second)
	at := func(d time.Duration) time.Time { return pausedAt.Add(d) }
	// Paused at pausedAt, reporting every minute.
	for m := time.Duration(0); m <= 14; m++ {
		tk.Progress(paused, 600_000_000, true, at(m*time.Minute))
	}
	idle := func(when time.Time) []*Stream { return tk.Idle(when, tk.IdleLimit) }
	if got := idle(at(3 * time.Minute)); len(got) != 1 || got[0] != silent {
		t.Errorf("at 3 min: idle %v, want the silent one only", got)
	}
	if got, e, _ := tk.ByID(paused.ID, "prof_a", at(14*time.Minute+30*time.Second)); got != paused || e != nil {
		t.Errorf("paused 14.5 min: %v %+v", got, e)
	}
	if got := idle(at(14*time.Minute + 30*time.Second)); len(got) != 1 || got[0] != silent {
		t.Errorf("paused 14.5 min: idle %v", got)
	}
	tk.Progress(paused, 600_000_000, true, at(15*time.Minute))
	late := at(15*time.Minute + time.Second)
	if got := idle(late); len(got) != 2 {
		t.Errorf("paused past 15 min: idle %v, want both", got)
	}
	if got, e, ok := tk.ByID(paused.ID, "prof_a", late); !ok || got != nil || e == nil || e.Reason != "expired" {
		t.Errorf("paused past 15 min, by its ID: %v %+v %v", got, e, ok)
	}
	if _, ok := tk.ByTicket(paused.Ticket, "sess_a", "prof_a", late); ok {
		t.Error("paused past 15 min, its ticket worked")
	}

	// A resume before the limit starts it over.
	again := &Stream{AccountID: "acct_c", ProfileID: "prof_c", SessionID: "sess_c"}
	tk.Add(again, 0, now)
	for m := time.Duration(0); m <= 10; m++ {
		tk.Progress(again, 0, true, now.Add(m*time.Minute))
	}
	tk.Progress(again, 0, false, now.Add(10*time.Minute+30*time.Second))
	for m := time.Duration(11); m <= 20; m++ {
		tk.Progress(again, 0, true, now.Add(m*time.Minute))
	}
	if got, e, _ := tk.ByID(again.ID, "prof_c", now.Add(20*time.Minute+30*time.Second)); got != again || e != nil {
		t.Errorf("paused twice, 10 min each: %v %+v", got, e)
	}

	// A paired server's viewer's playback keeps MSFP's rules: no pause
	// limit here.
	peer := &Stream{SessionID: PeerPrefix + "peer_a/play_x"}
	tk.Add(peer, 0, now)
	tk.Progress(peer, 0, true, now)
	for _, s := range idle(now.Add(time.Hour)) {
		if s == peer {
			t.Error("a peer's paused playback ended by the pause limit")
		}
	}
}
