package api_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/playback"
)

// A delivery's segments come from its Maker by the names in Overfin's
// playlist only, with the segment format's own type, whole to this
// server's viewers (a Range left out), and only to the playback's own
// session.
func TestDeliverySegments(t *testing.T) {
	p := playedServer(t, options{})
	code, a, raw := play(t, p.srv, `{"titleId":"title_movie_tmdb_949","versionId":"`+heatCopy+`","delivery":"remux","mediaType":"video/mp2t"}`)
	if code != 201 {
		t.Fatalf("play: %d %s", code, raw)
	}
	base := "/api/v1/stream/" + a.Ticket + "/"

	get := func(path, rng string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", p.srv.URL+path, nil)
		req.Header.Set("Remote-User", subject)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		res, err := client(p.srv, subject).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}

	res, body := get(base+"seg0.ts", "")
	if res.StatusCode != 200 || body != tsSegment || res.Header.Get("Content-Type") != "video/mp2t" {
		t.Fatalf("seg0.ts: %d %q %s", res.StatusCode, body, res.Header.Get("Content-Type"))
	}
	// A viewer's Range isn't passed on: the segment comes whole.
	res, body = get(base+"seg0.ts", "bytes=2-5")
	if res.StatusCode != 200 || body != tsSegment {
		t.Errorf("seg0.ts with a Range: %d %q", res.StatusCode, body)
	}

	// Names Overfin's playlist doesn't give aren't served.
	for _, name := range []string{"seg1.ts", "seg0.mp4", "init.mp4", "0.ts", "../seg0.ts", "seg0.ts?x=1", "SEG0.ts"} {
		if res, _ := get(base+name, ""); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", name, res.StatusCode)
		}
	}
	// Another person's session can't use the ticket.
	if code, _ := getAs(t, p.srv, "someone-else", base+"seg0.ts"); code != http.StatusNotFound && code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Errorf("another person: %d", code)
	}
}

// A paired server's segments, through A: A's viewer reads A's playlists,
// whose names A gives, and gets B's segment, fetched by A's engine from B
// (B's ticket never leaves A).
func TestPeerSegmentThroughA(t *testing.T) {
	x := pairForPlay(t)
	var page struct{ Copies []wire.Copy }
	get(t, x.srvA, "/api/v1/titles/title_movie_tmdb_949", &page)
	status, s := x.start(t, `{"titleId":"title_movie_tmdb_949","versionId":"`+page.Copies[0].ID+`","delivery":"remux","mediaType":"video/mp2t"}`)
	if status != 201 || s.Protocol != "hls" {
		t.Fatalf("remux from B: %d %+v", status, s)
	}
	base := "/api/v1/stream/" + s.Ticket + "/"
	code, master := viewerGet(t, x.srvA, base+"master.m3u8")
	if code != 200 {
		t.Fatalf("master: %d", code)
	}
	media := ""
	for _, l := range strings.Split(master, "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			media = l
			break
		}
	}
	code, list := viewerGet(t, x.srvA, base+media)
	if code != 200 {
		t.Fatalf("media playlist %q: %d %s\nmaster: %s", media, code, list, master)
	}
	seg := ""
	for _, l := range strings.Split(list, "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			seg = l
			break
		}
	}
	if seg == "" || strings.Contains(seg, live0Ticket(t, x)) || strings.Contains(seg, "/") {
		t.Fatalf("A's segment name: %q", seg)
	}
	if code, body := viewerGet(t, x.srvA, base+seg); code != 200 || body != tsSegment {
		t.Errorf("segment through A: %d %q", code, body)
	}
	// A range of it, in each of MSFP's three forms: A's viewer gets those
	// bytes.
	n := len(tsSegment)
	for h, want := range map[string]string{"bytes=3-9": tsSegment[3:10], "bytes=5-": tsSegment[5:], "bytes=-4": tsSegment[n-4:]} {
		req, _ := http.NewRequest("GET", x.srvA.URL+base+seg, nil)
		req.Header.Set("Remote-User", subject)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Range", h)
		res, err := client(x.srvA, subject).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 206 || string(b) != want {
			t.Errorf("%s through A: %d %q, want %q", h, res.StatusCode, b, want)
		}
	}
	// B's Maker failing: a segment late or its run failed, busy for A's
	// viewer; a delivery gone, not found.
	for err, want := range map[error]int{&delivery.Refusal{Status: 503, Problem: wire.ProblemServerBusy, Why: "segment-late"}: 503,
		delivery.ErrGone: 404} {
		x.played.maker.mu.Lock()
		x.played.maker.segErr = err
		x.played.maker.mu.Unlock()
		if code, _ := viewerGet(t, x.srvA, base+seg); code != want {
			t.Errorf("B's Maker answering %v: A's viewer got %d, want %d", err, code, want)
		}
	}
	x.played.maker.mu.Lock()
	x.played.maker.segErr = nil
	x.played.maker.mu.Unlock()
}

func live0Ticket(t *testing.T, x *twoServers) string {
	t.Helper()
	live := livePlaybacks(x.onB)
	if len(live) != 1 {
		t.Fatalf("B's playbacks: %d", len(live))
	}
	return live[0].Ticket
}

// A playback that ends (an administrator's stop, a sign-out, a takeover)
// takes the segment being sent along (rules 45, 49): the rest of it
// doesn't go. The whole segment went.
func TestSegmentStopsWithItsPlayback(t *testing.T) {
	p := playedServer(t, options{})
	big := bytes.Repeat([]byte("x"), 64<<20)
	p.maker.mu.Lock()
	p.maker.segBody = big
	p.maker.mu.Unlock()
	code, a, raw := play(t, p.srv, `{"titleId":"title_movie_tmdb_949","versionId":"`+heatCopy+`","delivery":"remux","mediaType":"video/mp2t"}`)
	if code != 201 {
		t.Fatalf("play: %d %s", code, raw)
	}
	req, _ := http.NewRequest("GET", p.srv.URL+"/api/v1/stream/"+a.Ticket+"/seg0.ts", nil)
	req.Header.Set("Remote-User", subject)
	res, err := client(p.srv, subject).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if _, err := io.ReadFull(res.Body, make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	for _, s := range p.tickets.Where(func(*playback.Stream) bool { return true }) {
		p.tickets.Remove(s, "stopped", "admin", time.Now())
	}
	n, _ := io.Copy(io.Discard, res.Body)
	if got := n + 64<<10; got >= int64(len(big)) {
		t.Errorf("the whole segment went after its playback ended: %d bytes", got)
	}
}
