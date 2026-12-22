package playback

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
)

// A download of this server's own accounts lives its 24 hours: no idle
// limit, no pause limit, whatever the janitor's idle; then it ends. Its
// ticket works in its session for any profile, or none; never in another
// session.
func TestDownloadLife(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Now()
	dl := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", Purpose: wire.PurposeDownload}
	play := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a"}
	tk.Add(dl, 0, now)
	tk.Add(play, 0, now)
	tk.Progress(dl, 0, true, now)
	at := now.Add(3 * time.Hour)
	if idle := tk.Idle(at, 2*time.Minute); len(idle) != 1 || idle[0] != play {
		t.Errorf("idle after 3 hours: %v", idle)
	}
	for _, profile := range []string{"prof_a", "prof_b", ""} {
		if got, ok := tk.ByTicket(dl.Ticket, "sess_a", profile, at); !ok || got != dl {
			t.Errorf("its session on profile %q: refused", profile)
		}
	}
	if _, ok := tk.ByTicket(dl.Ticket, "sess_b", "prof_a", at); ok {
		t.Error("another session read it")
	}
	if _, ok := tk.ByTicket(play.Ticket, "sess_a", "prof_b", now); ok {
		t.Error("a play's ticket read by another profile")
	}
	if _, ended, ok := tk.ByID(dl.ID, "prof_a", at); !ok || ended != nil {
		t.Errorf("a download after 3 idle hours: %v %v", ended, ok)
	}
	if idle := tk.Idle(now.Add(24*time.Hour+time.Second), 2*time.Minute); len(idle) != 2 {
		t.Errorf("past 24 hours: %v", idle)
	}
	if _, ok := tk.ByTicket(dl.Ticket, "sess_a", "prof_a", now.Add(24*time.Hour+time.Second)); ok {
		t.Error("read past its 24 hours")
	}
	if live := tk.Live(at); len(live) != 2 || live[0].Download == live[1].Download {
		t.Errorf("live: %+v", live)
	}
}

// Downloads count against the account's downloads, never its streams:
// a download takes no stream and none is taken over to make room for it
// (rule 49), a stream past the limit takes over the oldest stream, never
// a download; with downloads all in use, or none allowed, refused. A
// conversion still takes a transcode.
func TestDownloadsCountedApart(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Now()
	lim := Limits{MaxStreams: 1, MaxDownloads: 1, MaxTranscodes: 1}
	stream := func(purpose string, converts bool) *Stream {
		s := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", Purpose: purpose}
		if converts {
			s.Delivery = &delivery.Started{Plan: &delivery.Plan{Kind: delivery.KindTranscode, VideoConverted: true}}
		}
		return s
	}
	first := stream("", false)
	if _, err := tk.Admit(first, 0, now, lim, "Laptop"); err != nil {
		t.Fatal(err)
	}
	dl := stream(wire.PurposeDownload, true)
	if ended, err := tk.Admit(dl, 0, now.Add(time.Second), lim, "Phone"); err != nil || len(ended) != 0 {
		t.Fatalf("a download beside the stream: %v %v", ended, err)
	}
	tk.Begin(dl, nil, nil, now)
	tk.Begin(first, nil, nil, now)
	if _, err := tk.Admit(stream(wire.PurposeDownload, false), 0, now, lim, "Tablet"); !errors.Is(err, ErrDownloadLimit) {
		t.Errorf("a second download: %v", err)
	}
	if _, err := tk.Admit(stream(wire.PurposeDownload, false), 0, now, Limits{MaxStreams: 1}, "Tablet"); !errors.Is(err, ErrDownloadLimit) {
		t.Errorf("no downloads allowed: %v", err)
	}
	// The transcode is the download's.
	if _, err := tk.Admit(stream("", true), 0, now, lim, "TV"); !errors.Is(err, ErrServerBusy) {
		t.Errorf("a transcode beside the download's: %v", err)
	}
	second := stream("", false)
	if _, err := tk.Admit(second, 0, now.Add(2*time.Second), lim, "TV"); err != nil {
		t.Fatal(err)
	}
	if taken, _ := tk.Begin(second, nil, nil, now); len(taken) != 1 || taken[0] != first {
		t.Errorf("taken over: %v", taken)
	}
	if !tk.Current(dl) {
		t.Error("the download was taken over")
	}
}

// A download's reads are paced at its cap: a second's worth at once, the
// rest at nine tenths of the cap, never refused; it ends with its context.
func TestPacer(t *testing.T) {
	clock := time.Unix(1000, 0)
	p := NewPacer(80) // 10,000 bytes a second
	p.now = func() time.Time { return clock }
	p.last = clock
	ctx := context.Background()
	if err := p.Take(ctx, 10_000); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	clock = clock.Add(time.Second) // 9,000 bytes back
	if err := p.Take(ctx, 9_000); err != nil || time.Since(start) > 500*time.Millisecond {
		t.Errorf("within the refill: %v %v", err, time.Since(start))
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := p.Take(cancelled, 9_000); err == nil {
		t.Error("waited past its context")
	}
	// Past the cap (the cancelled read took its share): waits.
	start = time.Now()
	clock = clock.Add(time.Second)
	if err := p.Take(ctx, 900); err != nil || time.Since(start) < 50*time.Millisecond {
		t.Errorf("past the cap: %v %v", err, time.Since(start))
	}
}

// A download of a paired server's copy ends here before its playback
// there does: that one's 24 hours began first, while the play there was
// answered (PeerCallTime at most). Read in its last seconds, it would
// otherwise be found gone there, as if that server's operator stopped it.
func TestRemoteDownloadEndsFirst(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Now()
	dl := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", Purpose: wire.PurposeDownload, Remote: &Remote{}}
	own := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", Purpose: wire.PurposeDownload}
	tk.Add(dl, 0, now)
	tk.Add(own, 0, now)
	at := now.Add(wire.DownloadLife - PeerCallTime)
	if _, ok := tk.ByTicket(dl.Ticket, "sess_a", "prof_a", at); ok {
		t.Error("a paired copy's download read within the last PeerCallTime of its 24 hours")
	}
	if _, ok := tk.ByTicket(dl.Ticket, "sess_a", "prof_a", at.Add(-time.Second)); !ok {
		t.Error("a paired copy's download refused before that")
	}
	if _, ok := tk.ByTicket(own.Ticket, "sess_a", "prof_a", at); !ok {
		t.Error("an own copy's download refused before its 24 hours")
	}
}

// A conversion download of this server's own accounts with no reads for
// DownloadMadeIdle ends (decided 2026-12-22): its ffmpeg run holds a
// transcode the server's others wait for; a file's download, or one
// read within the limit, lives on. A paired server's viewer's is left
// to the MSFP engine, as ever.
func TestDownloadConversionIdle(t *testing.T) {
	tk := NewTickets(24 * time.Hour)
	now := time.Now()
	hls := func() *delivery.Started {
		return &delivery.Started{Plan: &delivery.Plan{Kind: delivery.KindTranscode, VideoConverted: true}, Protocol: wire.ProtocolHLS, ID: "d1"}
	}
	conv := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", Purpose: wire.PurposeDownload, Delivery: hls()}
	read := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", Purpose: wire.PurposeDownload, Delivery: hls()}
	file := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: "sess_a", Purpose: wire.PurposeDownload,
		Delivery: &delivery.Started{Plan: &delivery.Plan{}, Protocol: wire.ProtocolFile}}
	peer := &Stream{AccountID: "acct_a", ProfileID: "prof_a", SessionID: PeerPrefix + "b", Purpose: wire.PurposeDownload, Delivery: hls()}
	for _, s := range []*Stream{conv, read, file, peer} {
		tk.Add(s, 0, now)
	}
	if _, ok := tk.ByTicket(read.Ticket, "sess_a", "prof_a", now.Add(DownloadMadeIdle-time.Minute)); !ok {
		t.Fatal("a conversion read within the limit refused")
	}
	at := now.Add(DownloadMadeIdle + time.Second)
	if idle := tk.Idle(at, 2*time.Minute); len(idle) != 1 || idle[0] != conv {
		t.Errorf("idle past %v: %v", DownloadMadeIdle, idle)
	}
	if _, ok := tk.ByTicket(conv.Ticket, "sess_a", "prof_a", at); ok {
		t.Error("an idle conversion download read")
	}
	if _, ok := tk.ByTicket(file.Ticket, "sess_a", "prof_a", now.Add(3*time.Hour)); !ok {
		t.Error("a file download refused after 3 idle hours")
	}
}
