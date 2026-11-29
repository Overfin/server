package api_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"
)

// heatRemux is a play of Heat's copy as a remux in MPEG-TS, with more
// members.
func heatRemux(more string) string {
	return `{"titleId":"title_movie_tmdb_949","versionId":"` + heatCopy + `","delivery":"remux","mediaType":"video/mp2t"` + more + `}`
}

// segment fetches one of a stream's files in the subject's session.
func segment(t *testing.T, p *played, ticket, name string) (int, string) {
	t.Helper()
	return getAs(t, p.srv, subject, "/api/v1/stream/"+ticket+"/"+name)
}

// A renewal naming the stream its player continues (continues: its
// ticket) keeps the stream's address: the new playback is served under
// that ticket, its segments the new delivery's, the old one ended
// (replaced). After a restart of the server, the old playback unknown,
// the ticket is taken all the same, bound to the asking session.
func TestPlayContinuesKeepsTheAddress(t *testing.T) {
	p := playedServer(t, options{})
	code, old, raw := play(t, p.srv, heatRemux(`,"startPositionMs":1000`))
	if code != 201 || old.Protocol != "hls" {
		t.Fatalf("play: %d %s", code, raw)
	}
	if code, _ := segment(t, p, old.Ticket, "seg0.ts"); code != 200 {
		t.Fatalf("the first stream's segment: %d", code)
	}
	code, next, raw := play(t, p.srv, heatRemux(`,"startPositionMs":80000,"replaces":"`+old.ID+`","continues":"`+old.Ticket+`"`))
	if code != 201 || next.ID == old.ID || next.Ticket != old.Ticket || next.PositionMs != 80000 {
		t.Fatalf("continued: %d %s", code, raw)
	}
	if code, raw := getAs(t, p.srv, subject, "/api/v1/playback/"+old.ID); code != 410 || !strings.Contains(raw, "playback-stopped") {
		t.Errorf("the replaced one: %d %s", code, raw)
	}
	s, ok := p.tickets.Find(next.ID, time.Now())
	if !ok || s.Ticket != old.Ticket || p.maker.last().StartMs != 80000 {
		t.Fatalf("the new playback: %v %+v", ok, s)
	}
	// The same URLs, now the new playback's.
	for _, name := range []string{"master.m3u8", "v0.m3u8", "seg0.ts"} {
		if code, _ := segment(t, p, old.Ticket, name); code != 200 {
			t.Errorf("%s under the kept ticket: %d", name, code)
		}
	}
	if code, _ := getAs(t, p.srv, subject, "/api/v1/stream/"+old.Ticket+"/trickplay/0"); code != 200 {
		t.Errorf("a sheet under the kept ticket: %d", code)
	}
	if code, _ := getAs(t, p.srv, subject, "/api/v1/stream/"+old.Ticket+"/subtitles/s3/0"); code != 200 {
		t.Errorf("subtitles under the kept ticket: %d", code)
	}
	if n := len(p.tickets.Live(time.Now())); n != 1 {
		t.Errorf("playbacks: %d", n)
	}
	// Stopped, its ticket goes with it.
	if code, raw := post(t, p.srv, "/api/v1/playback/"+next.ID+"/stop", `{"positionMs":90000}`); code != 204 {
		t.Fatalf("stop: %d %s", code, raw)
	}
	if code, _ := segment(t, p, old.Ticket, "seg0.ts"); code != 404 {
		t.Errorf("a stopped stream's segment: %d", code)
	}

	// The server restarted (or the playback ended and was forgotten): a
	// ticket no playback holds is taken.
	code, again, raw := play(t, p.srv, heatRemux(`,"startPositionMs":90000,"replaces":"`+next.ID+`","continues":"`+old.Ticket+`"`))
	if code != 201 || again.Ticket != old.Ticket {
		t.Fatalf("continued after the old one was gone: %d %s", code, raw)
	}
	if code, _ := segment(t, p, old.Ticket, "seg0.ts"); code != 200 {
		t.Errorf("its segment: %d", code)
	}
	// Bound to its session, as any ticket (rule 45).
	if code, _ := getAs(t, p.srv, "someone-else", "/api/v1/stream/"+old.Ticket+"/seg0.ts"); code == 200 {
		t.Error("another person's session got the segment")
	}
	other := otherSession(t, p)
	if code, _ := other.get("/api/v1/stream/" + old.Ticket + "/seg0.ts"); code == 200 {
		t.Error("another session of the same person got the segment")
	}
}

// A continues the server can't vouch for is ignored: a new ticket, the
// player starts over. A ticket of a live playback not replaced, one not
// of the server's form, another title's, another session's or profile's
// playback while it is known, differing playlists.
func TestPlayContinuesRefused(t *testing.T) {
	p := playedServer(t, options{})
	_, old, _ := play(t, p.srv, heatRemux(""))
	newTicket := func(body string) {
		t.Helper()
		code, a, raw := play(t, p.srv, body)
		if code != 201 {
			t.Fatalf("%s: %d %s", body, code, raw)
		}
		if a.Ticket == old.Ticket {
			t.Errorf("%s: kept the ticket", body)
		}
		// The new one stopped, so the next case starts from old alone.
		post(t, p.srv, "/api/v1/playback/"+a.ID+"/stop", `{"positionMs":0}`)
	}
	// In use by a live playback this one doesn't replace.
	newTicket(heatRemux(`,"continues":"` + old.Ticket + `"`))
	// Not of the server's form: too short, too long, not base64url.
	for _, bad := range []string{old.Ticket[:31], old.Ticket + "A", "!" + old.Ticket[1:], ""} {
		newTicket(heatRemux(`,"continues":"` + bad + `"`))
	}
	if code, _, raw := play(t, p.srv, heatRemux(`,"continues":null`)); code != 400 {
		t.Errorf("a null continues: %d %s", code, raw)
	}
	// Another title, replacing it.
	code, up, raw := play(t, p.srv, `{"titleId":"title_movie_tmdb_14160","versionId":"`+upCopy+`","delivery":"remux","mediaType":"video/mp2t","replaces":"`+old.ID+`","continues":"`+old.Ticket+`"}`)
	if code != 201 || up.Ticket == old.Ticket {
		t.Fatalf("another title: %d %s", code, raw)
	}
	_, old, _ = play(t, p.srv, heatRemux(`,"replaces":"`+up.ID+`"`))

	// Another session, replacing it: the old one is known, not its.
	other := otherSession(t, p)
	code, raw = other.post("/api/v1/playback", heatRemux(`,"replaces":"`+old.ID+`","continues":"`+old.Ticket+`"`))
	if code != 201 || strings.Contains(raw, old.Ticket) {
		t.Fatalf("another session: %d %s", code, raw)
	}
	_, old, _ = play(t, p.srv, heatRemux(""))

	// Differing playlists: a delivery of other segments.
	p.maker.mu.Lock()
	p.maker.playlist = []byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXTINF:4.0,\nhls1/main/0.ts\n#EXT-X-ENDLIST\n")
	p.maker.mu.Unlock()
	code, a, raw := play(t, p.srv, heatRemux(`,"replaces":"`+old.ID+`","continues":"`+old.Ticket+`"`))
	if code != 201 || a.Ticket == old.Ticket {
		t.Fatalf("differing playlists: %d %s", code, raw)
	}
	p.maker.mu.Lock()
	p.maker.playlist = nil
	p.maker.mu.Unlock()
	// The old one replaced all the same.
	if code, _ := getAs(t, p.srv, subject, "/api/v1/playback/"+old.ID); code != 410 {
		t.Errorf("the replaced one: %d", code)
	}
	_, old, _ = play(t, p.srv, heatRemux(`,"replaces":"`+a.ID+`"`))

	// Another profile of the account, the old one known.
	limitedProfile(t, p.srv, fmt.Sprintf("%032x", 0xf1))
	code, a, raw = play(t, p.srv, heatRemux(`,"replaces":"`+old.ID+`","continues":"`+old.Ticket+`"`))
	if code == 201 && a.Ticket == old.Ticket {
		t.Errorf("another profile kept the ticket: %s", raw)
	}
}

// A paired server's title never continues a ticket: its stream is the
// paired server's, through the engine.
func TestPlayContinuesNotForPeers(t *testing.T) {
	x := pairForPlay(t)
	var page struct{ Copies []struct{ ID string } }
	get(t, x.srvA, "/api/v1/titles/title_movie_tmdb_949", &page)
	body := `{"titleId":"title_movie_tmdb_949","versionId":"` + page.Copies[0].ID + `","delivery":"remux","mediaType":"video/mp2t"`
	status, s := x.start(t, body+`}`)
	if status != 201 {
		t.Fatalf("remux from B: %d %+v", status, s)
	}
	status, next := x.start(t, body+`,"replaces":"`+s.ID+`","continues":"`+s.Ticket+`"}`)
	if status != 201 || next.Ticket == s.Ticket {
		t.Fatalf("continued a paired server's: %d %+v", status, next)
	}
}

// session is another browser session of the subject: its own cookies.
type session struct {
	t   *testing.T
	srv string
	c   *http.Client
}

func otherSession(t *testing.T, p *played) session {
	jar, _ := cookiejar.New(nil)
	return session{t: t, srv: p.srv.URL, c: &http.Client{Transport: p.srv.Client().Transport, Jar: jar}}
}

func (s session) do(method, path, body string) (int, string) {
	s.t.Helper()
	req, _ := http.NewRequest(method, s.srv+path, strings.NewReader(body))
	req.Header.Set("Remote-User", subject)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := s.c.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (s session) get(path string) (int, string)        { return s.do("GET", path, "") }
func (s session) post(path, body string) (int, string) { return s.do("POST", path, body) }
