package api_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/store"
)

// reportsToB keeps the progress and stop calls A sends B, and can make B
// answer them 503 (busy).
type reportsToB struct {
	mu    sync.Mutex
	calls []string // "progress {...}", "stop {...}"
	busy  atomic.Bool
}

func (rb *reportsToB) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call, ok := strings.CutPrefix(r.URL.Path, "/api/v1/federation/")
		if ok && (call == "progress" || call == "stop") {
			if rb.busy.Load() {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			rb.mu.Lock()
			rb.calls = append(rb.calls, call+" "+string(body))
			rb.mu.Unlock()
		}
		h.ServeHTTP(w, r)
	})
}

// with lists the calls holding s.
func (rb *reportsToB) with(s string) []string {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	var out []string
	for _, c := range rb.calls {
		if strings.Contains(c, s) {
			out = append(out, c)
		}
	}
	return out
}

// downloadsOnA sets A's test account's template's downloads.
func (x *twoServers) downloadsOnA(t *testing.T, atOnce, perDay, kbps int) {
	t.Helper()
	all, err := x.stA.Templates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, tm := range all {
		if tm.Name == "Test" {
			downloadsOn(t, x.stA, tm.ID, atOnce, perDay, kbps)
			return
		}
	}
	t.Fatal("no test template on A")
}

// downloadsOnB sets the downloads B allows A (its pairing's limits), and
// has A read them.
func (x *twoServers) downloadsOnB(t *testing.T, atOnce, perDay int) {
	t.Helper()
	ctx := context.Background()
	if err := x.b.SetLimits(ctx, x.aOnB.ID, msfp.Limits{Streams: 2, Transcodes: 1, Downloads: atOnce, DownloadsPerDay: perDay}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.a.ReadNow(ctx, x.bOnA.ID); err != nil {
		t.Fatal(err)
	}
}

// heatOnB is B's copy of Heat as A lists it.
func (x *twoServers) heatOnB(t *testing.T) wire.Copy {
	t.Helper()
	var page struct{ Copies []wire.Copy }
	if code := get(t, x.srvA, "/api/v1/titles/title_movie_tmdb_949", &page); code != 200 || len(page.Copies) != 1 {
		t.Fatalf("Heat on A: %d %+v", code, page)
	}
	return page.Copies[0]
}

// downloadFromB is a download on A of B's copy of Heat, as delivery file.
func (x *twoServers) downloadFromB(t *testing.T) (int, playAnswer, string) {
	t.Helper()
	return play(t, x.srvA, `{"titleId":"title_movie_tmdb_949","versionId":"`+x.heatOnB(t).ID+`","purpose":"download","delivery":"file"}`)
}

// A download of a paired server's copy (MSFP Media playing 6): asked of
// it as a play with purpose download, its bytes relayed by this server,
// with the paired server's etag. Both sides' limits apply, this server's
// first: its own refusals carry no detail, the paired server's "peer". A
// stream of the same title beside it doesn't replace it; the panel lists
// it as a download; stopping it here stops it there; a second play of
// the same copy (a second profile's) gets the same etag.
func TestPeerDownload(t *testing.T) {
	rb := &reportsToB{}
	x := pairForPlayWith(t, rb.wrap)
	c := x.heatOnB(t)
	// None on A's template: A refuses, B isn't asked.
	if code, a, raw := x.downloadFromB(t); code != 409 || a.Type != "stream-limit-reached" || a.Detail != "" {
		t.Fatalf("no downloads on A's template: %d %s", code, raw)
	}
	if n := len(livePlaybacks(x.onB)); n != 0 {
		t.Fatalf("B asked: %d", n)
	}
	// A allows some, B none (rule 46): B's refusal, said to be B's.
	x.downloadsOnA(t, 1, 3, 0)
	if code, a, raw := x.downloadFromB(t); code != 409 || a.Type != "stream-limit-reached" || a.Detail != "peer" {
		t.Fatalf("no downloads on the pairing: %d %s", code, raw)
	}
	x.downloadsOnB(t, 1, 2)
	code, dl, raw := x.downloadFromB(t)
	if code != 201 || dl.Protocol != "file" || dl.Method != "direct" || dl.VersionID != c.ID || dl.Etag != c.ETag ||
		dl.Etag == "" || dl.PositionMs != 0 || strings.Contains(raw, x.srvB.URL) {
		t.Fatalf("a download of B's copy: %d %s", code, raw)
	}
	// On B, a download of the pairing's; on A, one of the account's.
	onB := livePlaybacks(x.onB)
	if len(onB) != 1 || !onB[0].Download() || !strings.HasPrefix(onB[0].AccountID, playback.PeerPrefix) {
		t.Fatalf("B's playbacks: %d", len(onB))
	}
	if code, body := viewerGet(t, x.srvA, "/api/v1/stream/"+dl.Ticket+"/file"); code != 200 || body != string(x.played.file[:min(len(body), 4096)]) {
		t.Fatalf("the file through A: %d", code)
	}
	live := x.pbA.Tickets.Live(time.Now())
	if len(live) != 1 || !live[0].Download || live[0].Stream.Remote == nil {
		t.Fatalf("A's live view: %+v", live)
	}
	// A stream of the same title, in the same session, beside it: the
	// download goes on (a download is never replaced).
	s := x.playPeer(t)
	if _, ok := x.pbA.Tickets.Find(dl.ID, time.Now()); !ok {
		t.Fatal("a stream of the same title replaced the download")
	}
	post(t, x.srvA, "/api/v1/playback/"+s.ID+"/stop", `{}`)
	// A second at once: A's limit first, then B's.
	if code, a, raw := x.downloadFromB(t); code != 409 || a.Type != "stream-limit-reached" || a.Detail != "" {
		t.Errorf("a second at once, A's limit: %d %s", code, raw)
	}
	x.downloadsOnA(t, 2, 3, 0)
	if code, a, raw := x.downloadFromB(t); code != 409 || a.Type != "stream-limit-reached" || a.Detail != "peer" {
		t.Errorf("a second at once, B's limit: %d %s", code, raw)
	}
	// Stopped by an administrator on A: it ends on B too.
	if !x.pbA.EndByAdmin(dl.ID) {
		t.Fatal("the panel's stop")
	}
	waitFor(t, "B's download after A's panel stopped it", func() bool { return len(livePlaybacks(x.onB)) == 0 })
	// The same copy again (a second profile's: play, then stop): the same
	// etag; B's day then used up, and said to be B's.
	code, again, raw := x.downloadFromB(t)
	if code != 201 || again.Etag != dl.Etag {
		t.Fatalf("the copy again: %d %s", code, raw)
	}
	if code, body := post(t, x.srvA, "/api/v1/playback/"+again.ID+"/stop", `{}`); code != 204 {
		t.Fatalf("its stop: %d %s", code, body)
	}
	waitFor(t, "B's download after A's stop", func() bool { return len(livePlaybacks(x.onB)) == 0 })
	if code, a, raw := x.downloadFromB(t); code != 409 || a.Type != "stream-limit-reached" || a.Detail != "peer" {
		t.Errorf("B's day used up: %d %s", code, raw)
	}
	// A's day: three, B's limit lifted; the refused ones counted in none.
	x.downloadsOnB(t, 2, 0)
	code, third, raw := x.downloadFromB(t)
	if code != 201 {
		t.Fatalf("A's third of the day: %d %s", code, raw)
	}
	post(t, x.srvA, "/api/v1/playback/"+third.ID+"/stop", `{}`)
	if code, a, raw := x.downloadFromB(t); code != 409 || a.Type != "stream-limit-reached" || a.Detail != "" {
		t.Errorf("A's day used up: %d %s", code, raw)
	}
	// Kept for the profile, its pairing with it.
	acct, _ := x.stA.AccountBySubject(context.Background(), subject)
	kept, err := x.stA.DownloadPlays(context.Background(), ownerOf(t, x.stA, acct.ID))
	if err != nil || len(kept) != 3 || kept[0].Peer != x.bOnA.ID || kept[0].Remote == "" || kept[0].ItemID != "" ||
		kept[0].Title != "movie/tmdb/949" || kept[0].ETag != c.ETag {
		t.Fatalf("A's records: %+v %v", kept, err)
	}
}

// Other refusals of the paired server's come with "peer" too: a delivery
// it doesn't make for a download, no answer in time (busy now).
func TestPeerDownloadRefusals(t *testing.T) {
	var refuse atomic.Bool
	x := pairForPlayWith(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if refuse.Load() && r.URL.Path == "/api/v1/federation/play" {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	x.downloadsOnA(t, 2, 0, 0)
	x.downloadsOnB(t, 2, 0)
	c := x.heatOnB(t)
	refuse.Store(true)
	if code, a, raw := x.downloadFromB(t); code != 503 || a.Type != "server-busy" || a.Detail != "peer" {
		t.Errorf("B busy: %d %s", code, raw)
	}
	refuse.Store(false)
	// A copy B doesn't list (any more): not found, nothing asked.
	if code, _, raw := play(t, x.srvA, `{"titleId":"title_movie_tmdb_949","versionId":"vnonenonenonenonenonenonenone","purpose":"download","delivery":"file"}`); code != 404 {
		t.Errorf("a copy of none: %d %s", code, raw)
	}
	// A converted download B makes: through A, as HLS.
	code, conv, raw := play(t, x.srvA, `{"titleId":"title_movie_tmdb_949","versionId":"`+c.ID+`","purpose":"download","delivery":"transcode","transcode":{"maxHeight":720}}`)
	if code != 201 || conv.Method != "transcode" || conv.Protocol != "hls" {
		t.Fatalf("a converted download: %d %s", code, raw)
	}
	if code, body := viewerGet(t, x.srvA, "/api/v1/stream/"+conv.Ticket+"/master.m3u8"); code != 200 || !strings.HasPrefix(body, "#EXTM3U") {
		t.Errorf("its playlist through A: %d %q", code, body)
	}
	// The pairing ended: its download ends here at once; a new one is
	// not found.
	if err := x.a.End(context.Background(), x.bOnA.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "A's download after the pairing ended", func() bool {
		_, ok := x.pbA.Tickets.Find(conv.ID, time.Now())
		return !ok
	})
	if code, _, raw := play(t, x.srvA, `{"titleId":"title_movie_tmdb_949","versionId":"`+c.ID+`","purpose":"download","delivery":"file"}`); code != 404 {
		t.Errorf("after the pairing ended: %d %s", code, raw)
	}
}

// A paired server's copy's download's reports: kept here as an own
// copy's are, and passed on to it, the late ones with their at (live
// too); a live progress without at as watching's. B busy: kept here, the
// app told to send it again (503 server-busy "peer"), which changes
// nothing more here. The pairing ended: kept here, nothing passed on.
func TestPeerDownloadReports(t *testing.T) {
	rb := &reportsToB{}
	x := pairForPlayWith(t, rb.wrap)
	x.downloadsOnA(t, 1, 0, 0)
	x.downloadsOnB(t, 1, 0)
	code, dl, raw := x.downloadFromB(t)
	if code != 201 {
		t.Fatalf("download: %d %s", code, raw)
	}
	mine := client(x.srvA, subject)
	report := func(call, body string) (int, string) {
		t.Helper()
		return send(t, mine, x.srvA, subject, "POST", "/api/v1/playback/"+dl.ID+"/"+call, body)
	}
	now := time.Now().Unix()
	at := func(d int64) string { return strconv.FormatInt(now+d, 10) }
	// Live, without at: as watching's, to B at its pace.
	if code, body := report("progress", `{"positionMs":1000}`); code != 204 {
		t.Fatalf("a live progress: %d %s", code, body)
	}
	waitFor(t, "the live progress on B", func() bool { return len(rb.with(`"positionMs":1000`)) == 1 })
	// Live, with at (the copy watched from the device online): to B with
	// its at. (Times from now on are a few seconds ahead: the live report
	// without at counted as now, and an older at is ignored.)
	if code, body := report("progress", `{"positionMs":2000000,"at":`+at(5)+`}`); code != 204 {
		t.Fatalf("a live progress with at: %d %s", code, body)
	}
	if got := rb.with(`"at":` + at(5)); len(got) != 1 || !strings.HasPrefix(got[0], "progress ") ||
		!strings.Contains(got[0], `"positionMs":2000000`) {
		t.Fatalf("on B: %q", got)
	}
	// Its stop (complete): ended here and there, nothing recorded.
	if code, body := report("stop", `{}`); code != 204 {
		t.Fatalf("the download's stop: %d %s", code, body)
	}
	waitFor(t, "B's download after its stop", func() bool { return len(livePlaybacks(x.onB)) == 0 })
	// Late, with at: here and on B.
	if code, body := report("progress", `{"positionMs":3000000,"at":`+at(10)+`}`); code != 204 {
		t.Fatalf("a late progress: %d %s", code, body)
	}
	// Kept by the title at now at most (its at is a few seconds ahead).
	if st := heatState(t, mine, x.srvA); st.PositionMs != 3_000_000 || st.LastPlayedAt > time.Now().UTC().Format(time.RFC3339) {
		t.Errorf("A after a late progress: %+v", st)
	}
	if got := rb.with(`"at":` + at(10)); len(got) != 1 {
		t.Errorf("on B: %q", got)
	}
	// Older than one kept: ignored here, not passed on.
	if code, _ := report("progress", `{"positionMs":1,"at":`+at(7)+`}`); code != 204 {
		t.Errorf("an older one: %d", code)
	}
	if got := rb.with(`"at":` + at(7)); len(got) != 0 {
		t.Errorf("an older one on B: %q", got)
	}
	// B busy: kept here, the app told to send it again.
	rb.busy.Store(true)
	if code, body := report("progress", `{"positionMs":3500000,"at":`+at(15)+`}`); code != 503 || !strings.Contains(body, `"server-busy"`) ||
		!strings.Contains(body, `"peer"`) {
		t.Errorf("B busy: %d %s", code, body)
	}
	if st := heatState(t, mine, x.srvA); st.PositionMs != 3_500_000 {
		t.Errorf("A with B busy: %+v", st)
	}
	rb.busy.Store(false)
	if code, body := report("progress", `{"positionMs":3500000,"at":`+at(15)+`}`); code != 204 {
		t.Errorf("sent again: %d %s", code, body)
	}
	if got := rb.with(`"at":` + at(15)); len(got) != 1 {
		t.Errorf("sent again, on B: %q", got)
	}
	// Finished: watched here once, the stop with at on B.
	for range 2 {
		if code, body := report("stop", `{"positionMs":5500000,"at":`+at(20)+`}`); code != 204 {
			t.Fatalf("a late stop: %d %s", code, body)
		}
	}
	if st := heatState(t, mine, x.srvA); !st.Played || st.PlayCount != 1 {
		t.Errorf("A finished: %+v", st)
	}
	if got := rb.with(`"at":` + at(20)); len(got) != 2 || !strings.HasPrefix(got[0], "stop ") {
		t.Errorf("the late stops on B: %q", got)
	}
	// Without at, once ended: as for any ended playback.
	if code, _ := report("progress", `{"positionMs":1}`); code != 410 {
		t.Errorf("progress without at: %d", code)
	}
	// The pairing ended: kept here, nothing passed on.
	if err := x.a.End(context.Background(), x.bOnA.ID); err != nil {
		t.Fatal(err)
	}
	if code, body := report("progress", `{"positionMs":600000,"at":`+at(25)+`}`); code != 204 {
		t.Errorf("after the pairing ended: %d %s", code, body)
	}
	// (Heat, B's alone, no longer shows on A: read from the store.)
	acct, _ := x.stA.AccountBySubject(context.Background(), subject)
	states, err := x.stA.PersonalStates(context.Background(), ownerOf(t, x.stA, acct.ID), []string{"movie/tmdb/949"})
	if err != nil || states["movie/tmdb/949"].PositionMs != 600_000 {
		t.Errorf("A after the pairing ended: %+v %v", states, err)
	}
	if got := rb.with(`"at":` + at(25)); len(got) != 0 {
		t.Errorf("passed on after the pairing ended: %q", got)
	}
}

// A download's late stop while it's under way: kept here, passed on with
// its at, and the download ends both sides.
func TestPeerDownloadLiveStopAt(t *testing.T) {
	rb := &reportsToB{}
	x := pairForPlayWith(t, rb.wrap)
	x.downloadsOnA(t, 1, 0, 0)
	x.downloadsOnB(t, 1, 0)
	_, dl, raw := x.downloadFromB(t)
	if dl.ID == "" {
		t.Fatalf("download: %s", raw)
	}
	at := strconv.FormatInt(time.Now().Unix()-10, 10)
	if code, body := post(t, x.srvA, "/api/v1/playback/"+dl.ID+"/stop", `{"positionMs":1200000,"at":`+at+`}`); code != 204 {
		t.Fatalf("stop: %d %s", code, body)
	}
	if _, ok := x.pbA.Tickets.Find(dl.ID, time.Now()); ok {
		t.Error("live on A after its stop")
	}
	waitFor(t, "B's download after A's stop", func() bool { return len(livePlaybacks(x.onB)) == 0 })
	if got := rb.with(`"at":` + at); len(got) != 1 || !strings.HasPrefix(got[0], "stop ") {
		t.Errorf("on B: %q", got)
	}
	if st := heatState(t, client(x.srvA, subject), x.srvA); st.PositionMs != 1_200_000 {
		t.Errorf("on A: %+v", st)
	}
}

// A paired server's copy's download is paced here too, at the account
// template's speed cap: a second's worth at once, the rest at the cap.
func TestPeerDownloadPaced(t *testing.T) {
	x := pairForPlay(t)
	x.downloadsOnA(t, 1, 0, 40) // 5,000 bytes a second
	x.downloadsOnB(t, 1, 0)
	_, dl, raw := x.downloadFromB(t)
	if dl.Ticket == "" {
		t.Fatalf("download: %s", raw)
	}
	start := time.Now()
	req, _ := http.NewRequest("GET", x.srvA.URL+"/api/v1/stream/"+dl.Ticket+"/file", nil)
	req.Header.Set("Remote-User", subject)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := client(x.srvA, subject).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(b) != string(x.played.file) {
		t.Fatalf("read: %d %d bytes", res.StatusCode, len(b))
	}
	if took := time.Since(start); took < 800*time.Millisecond {
		t.Errorf("%d bytes at 5,000 a second in %v", len(b), took)
	}
}

// The paired server ends the download there (its operator): its stop
// sticks. A read of the file through this server isn't read on under a
// new download there (which counted another of B's day and undid the
// stop): it's refused as an ended ticket, saying an operator stopped it,
// as a stop in this server's own panel is; the download ends here too,
// and its record keeps the playback it had there.
func TestPeerDownloadStoppedThereSticks(t *testing.T) {
	x := pairForPlay(t)
	x.downloadsOnA(t, 1, 0, 0)
	x.downloadsOnB(t, 2, 0)
	_, dl, raw := x.downloadFromB(t)
	if dl.Ticket == "" {
		t.Fatalf("download: %s", raw)
	}
	acct, _ := x.stA.AccountBySubject(context.Background(), subject)
	owner := ownerOf(t, x.stA, acct.ID)
	kept, _ := x.stA.DownloadPlays(context.Background(), owner)
	if len(kept) != 1 {
		t.Fatalf("A's records: %+v", kept)
	}
	before := kept[0].Remote
	views := x.b.Playbacks()
	if len(views) != 1 {
		t.Fatalf("B's playbacks: %+v", views)
	}
	if err := x.b.StopPlayback(views[0].ID, msfp.EndOperator); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "B's download after its operator stopped it", func() bool { return len(livePlaybacks(x.onB)) == 0 })
	for i := range 2 {
		code, body := viewerGet(t, x.srvA, "/api/v1/stream/"+dl.Ticket+"/file")
		if code != 404 || !strings.Contains(body, `"ticket-refused"`) || !strings.Contains(body, `"detail":"ended-by-admin"`) {
			t.Fatalf("read %d after B ended it: %d %s", i, code, body)
		}
	}
	if n := len(x.b.Playbacks()); n != 0 {
		t.Errorf("B's playbacks after A's reads: %d (restarted there)", n)
	}
	if _, ok := x.pbA.Tickets.Find(dl.ID, time.Now()); ok {
		t.Error("A's download still live")
	}
	if code, body := post(t, x.srvA, "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":0}`); code != 410 {
		t.Errorf("its progress: %d %s", code, body)
	}
	kept, _ = x.stA.DownloadPlays(context.Background(), owner)
	if len(kept) != 1 || kept[0].Remote != before {
		t.Errorf("A's record after the reads: %+v (before %s)", kept, before)
	}
}

// The paired server out of reach when a download's read fails there: the
// read is answered busy, said to be the paired server's, and the
// download stays live, read on once the server is back.
func TestPeerDownloadServerAwayIsBusy(t *testing.T) {
	var down atomic.Bool
	x := pairForPlayWith(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if down.Load() {
				if hj, ok := w.(http.Hijacker); ok {
					if c, _, err := hj.Hijack(); err == nil {
						c.Close()
						return
					}
				}
			}
			h.ServeHTTP(w, r)
		})
	})
	x.downloadsOnA(t, 1, 0, 0)
	x.downloadsOnB(t, 2, 0)
	_, dl, raw := x.downloadFromB(t)
	if dl.Ticket == "" {
		t.Fatalf("download: %s", raw)
	}
	down.Store(true)
	code, body := viewerGet(t, x.srvA, "/api/v1/stream/"+dl.Ticket+"/file")
	if code != 503 || !strings.Contains(body, `"server-busy"`) || !strings.Contains(body, `"detail":"peer"`) {
		t.Fatalf("a read with B away: %d %s", code, body)
	}
	if _, ok := x.pbA.Tickets.Find(dl.ID, time.Now()); !ok {
		t.Fatal("A's download ended with B away")
	}
	down.Store(false)
	if code, _ := viewerGet(t, x.srvA, "/api/v1/stream/"+dl.Ticket+"/file"); code != 200 {
		t.Errorf("a read with B back: %d", code)
	}
}

// A download of a paired server's copy for a named profile of the
// session's account (profileId): that profile's, here and in its records.
func TestPeerDownloadForProfile(t *testing.T) {
	x := pairForPlay(t)
	x.downloadsOnA(t, 1, 0, 0)
	x.downloadsOnB(t, 1, 0)
	ctx := context.Background()
	acct, _ := x.stA.AccountBySubject(ctx, subject)
	two, err := x.stA.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Two", Kind: "standard"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	code, dl, raw := play(t, x.srvA, `{"titleId":"title_movie_tmdb_949","versionId":"`+x.heatOnB(t).ID+
		`","purpose":"download","delivery":"file","profileId":"`+two.ID+`"}`)
	if code != 201 {
		t.Fatalf("Two's download of B's copy: %d %s", code, raw)
	}
	if s, ok := x.pbA.Tickets.Find(dl.ID, time.Now()); !ok || s.ProfileID != two.ID {
		t.Errorf("its playback's profile: %+v", s)
	}
	if kept, err := x.stA.DownloadPlays(ctx, two.ID); err != nil || len(kept) != 1 || kept[0].ID != dl.ID {
		t.Errorf("Two's records: %+v %v", kept, err)
	}
	if kept, _ := x.stA.DownloadPlays(ctx, ownerOf(t, x.stA, acct.ID)); len(kept) != 0 {
		t.Errorf("the owner's records: %+v", kept)
	}
	post(t, x.srvA, "/api/v1/playback/"+dl.ID+"/stop", `{}`)
}

// A converted download of a paired server's copy its operator stopped
// there sticks as a file's does: its playlists' and segments' reads say
// so (ended-by-admin), the download ends here, and nothing starts again
// there. A read of something it never had ends nothing.
func TestPeerConversionDownloadStoppedThereSticks(t *testing.T) {
	x := pairForPlay(t)
	x.downloadsOnA(t, 1, 0, 0)
	x.downloadsOnB(t, 2, 0)
	c := x.heatOnB(t)
	code, conv, raw := play(t, x.srvA, `{"titleId":"title_movie_tmdb_949","versionId":"`+c.ID+`","purpose":"download","delivery":"transcode","transcode":{"maxHeight":720}}`)
	if code != 201 || conv.Protocol != "hls" {
		t.Fatalf("a converted download: %d %s", code, raw)
	}
	if code, body := viewerGet(t, x.srvA, "/api/v1/stream/"+conv.Ticket+"/master.m3u8"); code != 200 || !strings.Contains(body, "v0.m3u8") {
		t.Fatalf("its playlist: %d %q", code, body)
	}
	if code, body := viewerGet(t, x.srvA, "/api/v1/stream/"+conv.Ticket+"/nope.ts"); code != 404 || strings.Contains(body, "ended-by-admin") {
		t.Errorf("a segment it never had: %d %s", code, body)
	}
	if _, ok := x.pbA.Tickets.Find(conv.ID, time.Now()); !ok {
		t.Fatal("a read of a segment it never had ended the download")
	}
	views := x.b.Playbacks()
	if len(views) != 1 {
		t.Fatalf("B's playbacks: %+v", views)
	}
	if err := x.b.StopPlayback(views[0].ID, msfp.EndOperator); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "B's download after its operator stopped it", func() bool { return len(livePlaybacks(x.onB)) == 0 })
	for _, name := range []string{"v0.m3u8", "master.m3u8"} {
		code, body := viewerGet(t, x.srvA, "/api/v1/stream/"+conv.Ticket+"/"+name)
		if code != 404 || !strings.Contains(body, `"ticket-refused"`) || !strings.Contains(body, `"detail":"ended-by-admin"`) {
			t.Errorf("%s after B ended it: %d %s", name, code, body)
		}
	}
	if _, ok := x.pbA.Tickets.Find(conv.ID, time.Now()); ok {
		t.Error("A's download still live")
	}
	if n := len(x.b.Playbacks()); n != 0 {
		t.Errorf("B's playbacks after A's reads: %d", n)
	}
}
