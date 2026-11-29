package playback

import (
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
)

const servedPlaylist = "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:6.000,\nseg0.mp4\n#EXTINF:4.5,\nseg1.mp4\n#EXT-X-ENDLIST\n"

// hlsStream is a playback of this server's own copy, served as HLS, in
// session s1 for profile p1, registered.
func hlsStream(tk *Tickets, now time.Time, edit func(*Stream)) *Stream {
	s := &Stream{AccountID: "a1", ProfileID: "p1", SessionID: "s1", ItemID: "i1", SourceID: "i1",
		Delivery: &delivery.Started{Plan: &delivery.Plan{}, Protocol: wire.ProtocolHLS, Master: []byte("master")}, MediaPlaylist: []byte(servedPlaylist)}
	if edit != nil {
		edit(s)
	}
	tk.Add(s, 0, now)
	return s
}

// Continue gives a new playback the ticket of the stream its player
// continues only when the server vouches for it (see Continue).
func TestContinue(t *testing.T) {
	now := time.Now()
	tk := NewTickets(time.Hour)
	tk.IdleLimit = time.Minute
	old := hlsStream(tk, now, nil)
	ticket := old.Ticket
	if !TicketForm(ticket) {
		t.Fatalf("the server's own ticket isn't of its form: %q", ticket)
	}
	for _, bad := range []string{"", ticket[:31], ticket + "A", strings.Repeat("!", 32), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="} {
		if TicketForm(bad) {
			t.Errorf("of the form: %q", bad)
		}
	}

	// Live and not the one replaced: in use.
	s := hlsStream(tk, now, nil)
	if tk.Continue(s, ticket, nil, now) {
		t.Error("took a live playback's ticket it doesn't replace")
	}
	// Replaced, but not alike, or not the same person's.
	for name, edit := range map[string]func(*Stream){
		"another session": func(s *Stream) { s.SessionID = "s2" },
		"another profile": func(s *Stream) { s.ProfileID = "p2" },
		"another copy":    func(s *Stream) { s.ItemID, s.SourceID = "i2", "i2" },
		"another master":  func(s *Stream) { s.Delivery.Master = []byte("other") },
		"other segments":  func(s *Stream) { s.MediaPlaylist = []byte(strings.Replace(servedPlaylist, "4.5", "4.4", 1)) },
		"a file":          func(s *Stream) { s.Delivery.Protocol = wire.ProtocolFile },
		"a paired viewer": func(s *Stream) { s.Origin = "https://elsewhere.example" },
		"not a delivery":  func(s *Stream) { s.Delivery = nil; s.Remote = &Remote{} },
	} {
		n := hlsStream(tk, now, edit)
		if tk.Continue(n, ticket, old, now) {
			t.Errorf("%s: took the ticket", name)
		}
		tk.Remove(n, "stopped", "", now)
	}
	// Over by time (expired, not yet removed): taken by its own session's
	// and profile's only.
	later := now.Add(2 * time.Minute)
	for name, edit := range map[string]func(*Stream){
		"another session": func(s *Stream) { s.SessionID = "s2" },
		"another profile": func(s *Stream) { s.ProfileID = "p2" },
	} {
		n := hlsStream(tk, later, edit)
		if tk.Continue(n, ticket, nil, later) {
			t.Errorf("expired, %s: took the ticket", name)
		}
		tk.Remove(n, "stopped", "", later)
	}
	// The one replaced, alike (other tags, the same segments): taken; the
	// old one's end leaves it to the new one.
	n := hlsStream(tk, now, func(s *Stream) {
		s.MediaPlaylist = []byte(strings.Replace(servedPlaylist, "#EXT-X-TARGETDURATION:6\n", "#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:6\n", 1))
	})
	own := n.Ticket
	if !tk.Continue(n, ticket, old, now) || n.Ticket != ticket {
		t.Fatal("the one replaced: not taken")
	}
	tk.Remove(old, "replaced", "", now)
	if got, ok := tk.ByTicket(ticket, "s1", "p1", now); !ok || got != n {
		t.Fatal("the kept ticket doesn't find the new playback")
	}
	if _, ok := tk.ByTicket(own, "s1", "p1", now); ok {
		t.Error("its own ticket still works")
	}
	// Ended, removed: no playback holds it, so taken (a restart).
	tk.Remove(n, "stopped", "", now)
	again := hlsStream(tk, now, nil)
	if !tk.Continue(again, ticket, nil, now) {
		t.Error("a ticket no playback holds: not taken")
	}
	// A playback still starting, or a paired server's, takes nothing.
	start := &Stream{ProfileID: "p1", SessionID: "s1", Delivery: &delivery.Started{Plan: &delivery.Plan{}, Protocol: wire.ProtocolHLS}}
	if _, err := tk.Admit(start, 0, now, Limits{}, ""); err != nil {
		t.Fatal(err)
	}
	if tk.Continue(start, random(24), nil, now) {
		t.Error("a playback still starting took a ticket")
	}
}

// Two playlists are the same when their segments are: as many, of the
// same lengths and names, after the same initialization segment.
func TestSamePlaylist(t *testing.T) {
	a := []byte(servedPlaylist)
	for name, b := range map[string]string{
		"a segment more": strings.Replace(servedPlaylist, "#EXT-X-ENDLIST", "#EXTINF:2,\nseg2.mp4\n#EXT-X-ENDLIST", 1),
		"another length": strings.Replace(servedPlaylist, "6.000", "6.006", 1),
		"another name":   strings.Replace(servedPlaylist, "seg1.mp4", "seg1.ts", 1),
		"another init":   strings.Replace(servedPlaylist, "init.mp4", "init.m4s", 1),
	} {
		if SamePlaylist(a, []byte(b)) {
			t.Errorf("%s: the same", name)
		}
	}
	if !SamePlaylist(a, []byte(strings.ReplaceAll(servedPlaylist, "\n", "\r\n"))) {
		t.Error("CRLF: not the same")
	}
	if SamePlaylist(nil, nil) {
		t.Error("no segments: the same")
	}
}
