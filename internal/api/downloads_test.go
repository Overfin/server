package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/store"
)

// downloadsOn sets the test account's template's downloads: at once, a
// day, the speed cap.
func downloadsOn(t *testing.T, st *store.Store, tmpl string, atOnce, perDay, kbps int) {
	t.Helper()
	ctx := context.Background()
	all, err := st.Templates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tm := range all {
		if tm.ID == tmpl {
			tm.MaxDownloads, tm.DownloadsPerDay, tm.DownloadKbps = atOnce, perDay, kbps
			if err := st.UpdateTemplate(ctx, tmpl, *tm); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no template %s", tmpl)
}

// device is another browser or app of who: a session of its own.
func device(srv *httptest.Server) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Transport: srv.Client().Transport, Jar: jar}
}

// send makes a request as who through c.
func send(t *testing.T, c *http.Client, srv *httptest.Server, who, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Header.Set("Remote-User", who)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

const heatDownload = `{"titleId":"title_movie_tmdb_949","purpose":"download","delivery":"file"}`

// A download (MSFP Media playing 6) for the server's own accounts: none
// unless the template allows some; only the file or a conversion to a
// size; served from the start; counted against the account's downloads
// (at once, a day), never its streams: a stream never takes a download's
// place, nor a download a stream's (rule 49); a conversion still takes a
// transcode.
func TestDownloadPlay(t *testing.T) {
	var tmpl string
	p := playedServer(t, options{maxStreams: 1, maxTranscodes: 1, template: &tmpl})
	heat := `"titleId":"title_movie_tmdb_949"`
	if code, a, raw := play(t, p.srv, heatDownload); code != 409 || a.Type != "stream-limit-reached" {
		t.Fatalf("no downloads on the template: %d %s", code, raw)
	}
	if _, body := getAs(t, p.srv, subject, "/api/v1/me"); !strings.Contains(body, `"maxDownloads":0,"downloadsPerDay":0`) {
		t.Errorf("the account's limits: %s", body)
	}
	downloadsOn(t, p.st, tmpl, 1, 3, 0)
	if _, body := getAs(t, p.srv, subject, "/api/v1/me"); !strings.Contains(body, `"maxDownloads":1,"downloadsPerDay":3`) {
		t.Errorf("the account's limits, downloads on: %s", body)
	}
	for _, body := range []string{
		`{` + heat + `,"purpose":"download"}`,
		`{` + heat + `,"purpose":"download","delivery":"remux","mediaType":"video/mp4"}`,
		`{` + heat + `,"purpose":"download","delivery":"transcode","transcode":{"videoCodec":"h264"}}`,
		`{` + heat + `,"purpose":"download","delivery":"file","continues":"` + strings.Repeat("a", 32) + `"}`,
		`{` + heat + `,"purpose":"scan","delivery":"file"}`,
		`{` + heat + `,"purpose":"keep","delivery":"file"}`,
	} {
		if code, _, raw := play(t, p.srv, body); code != 400 {
			t.Errorf("%s: %d %s", body, code, raw)
		}
	}
	laptop := startDelivery(t, p.srv, "Laptop", `"delivery":"file"`)
	code, dl, raw := play(t, p.srv, `{`+heat+`,"purpose":"download","delivery":"file","startPositionMs":60000,"device":"Phone"}`)
	if code != 201 || dl.Protocol != "file" || dl.PositionMs != 0 || dl.Etag == "" {
		t.Fatalf("a download beside a stream: %d %s", code, raw)
	}
	if code, _ := getAs(t, p.srv, subject, "/api/v1/playback/"+laptop); code != 200 {
		t.Errorf("the stream beside the download: %d", code)
	}
	if code, a, raw := play(t, p.srv, `{`+heat+`,"purpose":"download","delivery":"transcode","transcode":{"maxHeight":720}}`); code != 409 ||
		a.Type != "stream-limit-reached" {
		t.Errorf("a second download at once: %d %s", code, raw)
	}
	// The one stream allowed: the new one takes the laptop's place, never
	// the download's.
	startDelivery(t, p.srv, "TV", `"delivery":"file"`)
	if code, _ := getAs(t, p.srv, subject, "/api/v1/playback/"+laptop); code != http.StatusGone {
		t.Errorf("the oldest stream: %d", code)
	}
	if _, ok := p.tickets.Find(dl.ID, time.Now()); !ok {
		t.Fatal("a stream took the download's place")
	}
	if code, body := post(t, p.srv, "/api/v1/playback/"+dl.ID+"/stop", `{}`); code != 204 {
		t.Fatalf("stop: %d %s", code, body)
	}
	// A conversion takes the transcode; watching then finds none.
	code, conv, raw := play(t, p.srv, `{`+heat+`,"purpose":"download","delivery":"transcode","transcode":{"maxHeight":720}}`)
	if code != 201 || conv.Method != "transcode" || p.tickets.Transcodes() != 1 {
		t.Fatalf("a converted download: %d %s", code, raw)
	}
	if code, a, raw := play(t, p.srv, `{"titleId":"title_movie_tmdb_14160","delivery":"transcode","transcode":{"videoCodec":"hevc"}}`); code != 503 ||
		a.Type != "server-busy" {
		t.Errorf("a transcode to watch beside it: %d %s", code, raw)
	}
	post(t, p.srv, "/api/v1/playback/"+conv.ID+"/stop", `{}`)
	// Three a day: the third goes, the fourth doesn't, stopped or not.
	code, third, raw := play(t, p.srv, heatDownload)
	if code != 201 {
		t.Fatalf("the day's third: %d %s", code, raw)
	}
	post(t, p.srv, "/api/v1/playback/"+third.ID+"/stop", `{}`)
	if code, a, raw := play(t, p.srv, heatDownload); code != 409 || a.Type != "stream-limit-reached" {
		t.Errorf("the day's fourth: %d %s", code, raw)
	}
}

// A download's ticket: read in its session whatever profile it is on, or
// none chosen; never in another session, nor in kids mode on another
// profile. It lives without the idle limit, the janitor ending only
// what's idle beside it, until its 24 hours.
func TestDownloadTicket(t *testing.T) {
	var tmpl string
	var pb api.Playback
	p := playedServer(t, options{template: &tmpl, playback: &pb})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	ctx := context.Background()
	acct, err := p.st.AccountBySubject(ctx, subject)
	if err != nil {
		t.Fatal(err)
	}
	_, dl, raw := play(t, p.srv, heatDownload)
	if dl.Ticket == "" {
		t.Fatalf("download: %s", raw)
	}
	sessions, _ := p.st.Sessions(ctx, acct.ID)
	if len(sessions) != 1 {
		t.Fatalf("sessions: %d", len(sessions))
	}
	mine := client(p.srv, subject)
	read := func(c *http.Client) (int, string) {
		t.Helper()
		return send(t, c, p.srv, subject, "GET", "/api/v1/stream/"+dl.Ticket+"/file", "")
	}
	if code, body := read(mine); code != 200 || body != string(p.file) {
		t.Fatalf("read: %d %d bytes", code, len(body))
	}
	watch := startDelivery(t, p.srv, "Laptop", `"delivery":"file"`)
	pb.EndIdle(time.Now().Add(time.Hour))
	if code, _ := getAs(t, p.srv, subject, "/api/v1/playback/"+watch); code != http.StatusGone {
		t.Errorf("the playback idle for an hour: %d", code)
	}
	if code, _ := read(mine); code != 200 {
		t.Errorf("the download after an idle hour: %d", code)
	}
	if code, body := read(device(p.srv)); code != 404 || !strings.Contains(body, "ticket-refused") {
		t.Errorf("another session: %d, %d bytes", code, len(body))
	}
	// Another profile chosen.
	two, err := p.st.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Two", Kind: "standard"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := post(t, p.srv, "/api/v1/profiles/"+two.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("to Two: %d %s", code, body)
	}
	if code, _ := read(mine); code != 200 {
		t.Errorf("on another profile: %d", code)
	}
	// None chosen: the owner has a PIN, the session's profile is gone.
	owner := ownerOf(t, p.st, acct.ID)
	p.st.SetPIN(ctx, acct.ID, owner, []byte("hash"))
	p.st.DeleteProfile(ctx, acct.ID, two.ID)
	if code, body := getAs(t, p.srv, subject, "/api/v1/libraries"); code != 403 || !strings.Contains(body, "profile-required") {
		t.Fatalf("no profile: %d %s", code, body)
	}
	if code, _ := read(mine); code != 200 {
		t.Errorf("with no profile: %d", code)
	}
	if code, body := send(t, mine, p.srv, subject, "GET", "/api/v1/stream/"+strings.Repeat("a", 32)+"/file", ""); code != 403 ||
		!strings.Contains(body, "profile-required") {
		t.Errorf("another ticket with no profile: %d %s", code, body)
	}
	// Kids mode, on a kids profile: another profile's download is refused.
	kid, _ := p.st.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Kid", Kind: "kids"}, 5)
	login, _, err := p.st.CreateLogin(ctx, subject, nil, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p.st.SetLoginKids(ctx, login.ID, kid.ID)
	p.st.SetSessionLogin(ctx, sessions[0].ID, login.ID)
	p.st.SetActiveProfile(ctx, sessions[0].ID, acct.ID, kid.ID)
	if code, body := read(mine); code != 404 || !strings.Contains(body, "ticket-refused") {
		t.Errorf("in kids mode: %d, %d bytes", code, len(body))
	}
	if code, body := post(t, p.srv, "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":600000,"at":`+
		strconv.FormatInt(time.Now().Unix(), 10)+`}`); code != 404 {
		t.Errorf("its report in kids mode: %d %s", code, body)
	}
	// Past its 24 hours, it ends.
	pb.EndIdle(time.Now().Add(24*time.Hour + time.Minute))
	if _, ok := p.tickets.Find(dl.ID, time.Now()); ok {
		t.Error("live past its 24 hours")
	}
}

// ownerOf is an account's owner profile.
func ownerOf(t *testing.T, st *store.Store, accountID string) string {
	t.Helper()
	profiles, err := st.Profiles(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range profiles {
		if pr.Owner {
			return pr.ID
		}
	}
	t.Fatal("no owner")
	return ""
}

// A download's reads are paced at its template's speed cap: a second's
// worth at once, the rest at the cap; a stream's aren't.
func TestDownloadPaced(t *testing.T) {
	var tmpl string
	p := playedServer(t, options{template: &tmpl, fileSize: 30_000})
	downloadsOn(t, p.st, tmpl, 1, 0, 80) // 10,000 bytes a second
	_, dl, _ := play(t, p.srv, heatDownload)
	start := time.Now()
	if code, body := getAs(t, p.srv, subject, "/api/v1/stream/"+dl.Ticket+"/file"); code != 200 || len(body) != 30_000 {
		t.Fatalf("read: %d %d", code, len(body))
	}
	if took := time.Since(start); took < 1500*time.Millisecond {
		t.Errorf("30,000 bytes at 10,000 a second in %v", took)
	}
	_, watch, _ := play(t, p.srv, `{"titleId":"title_movie_tmdb_949","delivery":"file"}`)
	start = time.Now()
	if code, _ := getAs(t, p.srv, subject, "/api/v1/stream/"+watch.Ticket+"/file"); code != 200 || time.Since(start) > time.Second {
		t.Errorf("a stream's read: %d in %v", code, time.Since(start))
	}
}

// heatState is what the profile of c did with Heat.
func heatState(t *testing.T, c *http.Client, srv *httptest.Server) (state struct {
	PositionMs   int64
	Played       bool
	PlayCount    int
	LastPlayedAt string
}) {
	t.Helper()
	_, body := send(t, c, srv, subject, "GET", "/api/v1/titles/title_movie_tmdb_949", "")
	var page struct {
		UserState *struct {
			PositionMs   int64
			Played       bool
			PlayCount    int
			LastPlayedAt string
		}
	}
	json.Unmarshal([]byte(body), &page)
	if page.UserState != nil {
		state = *page.UserState
	}
	return state
}

// A download's reports (MSFP Media playing 3, 4 and 6): its own stop
// records nothing; once it ended, progress and stop with at, for what was
// watched offline, are kept for 30 days after its play, from any session
// of the account, for the profile that downloaded; the latest at wins
// for the playback, and a report older than the title's last play leaves
// where the profile is; a finished viewing counts once per at. Without
// at, as any ended playback: progress 410, stop changes nothing.
func TestDownloadLateReports(t *testing.T) {
	var tmpl, dbPath string
	p := playedServer(t, options{template: &tmpl, dbPath: &dbPath})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	ctx := context.Background()
	acct, _ := p.st.AccountBySubject(ctx, subject)
	mine := client(p.srv, subject)
	_, dl, raw := play(t, p.srv, heatDownload)
	if dl.ID == "" {
		t.Fatalf("download: %s", raw)
	}
	report := func(c *http.Client, call, body string) (int, string) {
		t.Helper()
		return send(t, c, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/"+call, body)
	}
	if code, body := report(mine, "stop", `{}`); code != 204 {
		t.Fatalf("the download's stop: %d %s", code, body)
	}
	if st := heatState(t, mine, p.srv); st.LastPlayedAt != "" || st.PositionMs != 0 {
		t.Errorf("the download's stop recorded: %+v", st)
	}
	now := time.Now().Unix()
	at := func(d int64) string { return strconv.FormatInt(now+d, 10) }
	stamp := func(d int64) string { return time.Unix(now+d, 0).UTC().Format(time.RFC3339) }
	if code, body := report(mine, "progress", `{"positionMs":1200000,"at":`+at(-3600)+`}`); code != 204 {
		t.Fatalf("a late progress: %d %s", code, body)
	}
	if st := heatState(t, mine, p.srv); st.PositionMs != 1_200_000 || st.LastPlayedAt != stamp(-3600) {
		t.Errorf("after a late progress: %+v", st)
	}
	if code, _ := report(mine, "progress", `{"positionMs":600000,"at":`+at(-7200)+`}`); code != 204 {
		t.Errorf("an older one: %d", code)
	}
	if code, body := report(mine, "progress", `{"positionMs":1}`); code != 410 || !strings.Contains(body, "playback-stopped") {
		t.Errorf("progress without at: %d %s", code, body)
	}
	if code, _ := report(mine, "stop", `{"positionMs":1}`); code != 204 {
		t.Errorf("stop without at: %d", code)
	}
	for _, d := range []int64{-31 * 86400, 3600} {
		if code, _ := report(mine, "progress", `{"positionMs":1,"at":`+at(d)+`}`); code != 400 {
			t.Errorf("at %d from now: %d", d, code)
		}
	}
	if st := heatState(t, mine, p.srv); st.PositionMs != 1_200_000 {
		t.Errorf("ignored reports recorded: %+v", st)
	}
	// From another device, on another profile: kept for the profile that
	// downloaded.
	two, _ := p.st.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Two", Kind: "standard"}, 5)
	other := device(p.srv)
	if code, body := send(t, other, p.srv, subject, "POST", "/api/v1/profiles/"+two.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("to Two: %d %s", code, body)
	}
	if code, body := report(other, "progress", `{"positionMs":1500000,"at":`+at(-1800)+`}`); code != 204 {
		t.Fatalf("from another device: %d %s", code, body)
	}
	if st := heatState(t, mine, p.srv); st.PositionMs != 1_500_000 {
		t.Errorf("the owner's, reported from another device: %+v", st)
	}
	if st := heatState(t, other, p.srv); st.PositionMs != 0 || st.LastPlayedAt != "" {
		t.Errorf("Two's: %+v", st)
	}
	// Finished, past the credits: watched once, however often it's sent.
	for range 2 {
		if code, body := report(mine, "stop", `{"positionMs":4900000,"at":`+at(-600)+`}`); code != 204 {
			t.Fatalf("a late stop: %d %s", code, body)
		}
	}
	if st := heatState(t, mine, p.srv); !st.Played || st.PlayCount != 1 || st.PositionMs != 0 || st.LastPlayedAt != stamp(-600) {
		t.Errorf("finished: %+v", st)
	}
	// Watched since on the site: a later report of the download, older
	// than that play, leaves where the profile is.
	watch := startDelivery(t, p.srv, "Laptop", `"delivery":"file"`)
	post(t, p.srv, "/api/v1/playback/"+watch+"/progress", `{"positionMs":2000000}`)
	if code, _ := report(mine, "progress", `{"positionMs":300000,"at":`+at(-300)+`}`); code != 204 {
		t.Errorf("a late report older than the title's play: %d", code)
	}
	if st := heatState(t, mine, p.srv); st.PositionMs != 2_000_000 {
		t.Errorf("after a report older than the title's play: %+v", st)
	}
	// Another account's: unknown.
	if code, _ := send(t, client(p.srv, "other-subject"), p.srv, "other-subject", "POST", "/api/v1/playback/"+dl.ID+"/progress",
		`{"positionMs":1,"at":`+at(0)+`}`); code != 404 {
		t.Errorf("another account's report: %d", code)
	}
	// Past its 30 days, no longer.
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE download_plays SET played_at = played_at - 31 * 86400`); err != nil {
		t.Fatal(err)
	}
	if code, _ := report(mine, "progress", `{"positionMs":1,"at":`+at(0)+`}`); code != 410 {
		t.Errorf("past 30 days: %d", code)
	}
}
