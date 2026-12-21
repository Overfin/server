package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/delivery"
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

// A download an operator stopped in the panel: its ticket is refused as
// any ended one's, saying so (detail ended-by-admin) to its own session
// only, so the app doesn't make a new play of it; one its app stopped
// says nothing more.
func TestDownloadStoppedByOperator(t *testing.T) {
	var tmpl string
	var pb api.Playback
	p := playedServer(t, options{template: &tmpl, playback: &pb})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	_, dl, raw := play(t, p.srv, heatDownload)
	if dl.Ticket == "" {
		t.Fatalf("download: %s", raw)
	}
	mine := client(p.srv, subject)
	read := func(c *http.Client, ticket string) (int, string) {
		t.Helper()
		return send(t, c, p.srv, subject, "GET", "/api/v1/stream/"+ticket+"/file", "")
	}
	if code, _ := read(mine, dl.Ticket); code != 200 {
		t.Fatalf("read: %d", code)
	}
	if !pb.EndByAdmin(dl.ID) {
		t.Fatal("the panel's stop")
	}
	if code, body := read(mine, dl.Ticket); code != 404 || !strings.Contains(body, `"ticket-refused"`) || !strings.Contains(body, `"detail":"ended-by-admin"`) {
		t.Errorf("after the panel's stop: %d %s", code, body)
	}
	if code, body := read(device(p.srv), dl.Ticket); code != 404 || strings.Contains(body, "ended-by-admin") {
		t.Errorf("another session: %d %s", code, body)
	}
	_, own, raw := play(t, p.srv, heatDownload)
	if own.Ticket == "" {
		t.Fatalf("download: %s", raw)
	}
	post(t, p.srv, "/api/v1/playback/"+own.ID+"/stop", `{}`)
	if code, body := read(mine, own.Ticket); code != 404 || strings.Contains(body, "ended-by-admin") {
		t.Errorf("stopped by its app: %d %s", code, body)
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

// A download for a named profile of the session's account (profileId,
// downloads only): that profile's in what it may see, its ticket and its
// reports, under the account's downloads; never one switching to it
// would ask a PIN for, nor, from a kids profile or a session in kids mode,
// another profile's (kids-mode, for the app to try again later). A kids-mode session's reports on its own profile's
// download are taken, live and late; on another's, unknown.
func TestDownloadForProfile(t *testing.T) {
	var tmpl, dbPath string
	p := playedServer(t, options{template: &tmpl, dbPath: &dbPath})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	ctx := context.Background()
	acct, _ := p.st.AccountBySubject(ctx, subject)
	mine := client(p.srv, subject)
	owner := ownerOf(t, p.st, acct.ID)
	// Partner sees the films library only.
	code, body := post(t, p.srv, "/api/v1/profiles", `{"name":"Partner"}`)
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	if code != 201 {
		t.Fatalf("Partner: %d %s", code, body)
	}
	if code, body := put(t, p.srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":["lib_`+fmt.Sprintf("%032x", 0xf1)+`"]}`); code != 200 {
		t.Fatalf("Partner's library: %d %s", code, body)
	}
	ask := func(title, profile, rest string) string {
		return `{"titleId":"` + title + `","purpose":"download","delivery":"file","profileId":"` + profile + `"` + rest + `}`
	}
	playAs := func(c *http.Client, body string) (int, playAnswer, string) {
		t.Helper()
		code, raw := send(t, c, p.srv, subject, "POST", "/api/v1/playback", body)
		var a playAnswer
		json.Unmarshal([]byte(raw), &a)
		return code, a, raw
	}
	heat, up := "title_movie_tmdb_949", "title_movie_tmdb_14160"
	// Malformed: a play to watch for another profile, a profileId not of
	// an ID's form.
	for _, b := range []string{
		`{"titleId":"` + heat + `","delivery":"file","profileId":"` + partner.ID + `"}`,
		`{"titleId":"` + heat + `","purpose":"play","delivery":"file","profileId":"` + partner.ID + `"}`,
		ask(heat, "not an id", ""),
		`{"titleId":"` + heat + `","purpose":"download","delivery":"file","profileId":null}`,
	} {
		if code, _, raw := playAs(mine, b); code != 400 {
			t.Errorf("%s: %d %s", b, code, raw)
		}
	}
	// Another account's profile, none: as a title not there.
	for _, id := range []string{"prof_" + strings.Repeat("a", 26), ownerOf(t, p.st, otherAccount(t, p))} {
		if code, _, raw := playAs(mine, ask(heat, id, "")); code != 404 {
			t.Errorf("profile %s: %d %s", id, code, raw)
		}
	}
	// Partner's, from the owner's session: what Partner may see only (the
	// copy in music isn't).
	if code, _, raw := playAs(mine, ask(heat, partner.ID, `,"versionId":"`+heatMinimal+`"`)); code != 404 {
		t.Errorf("a copy Partner may not see: %d %s", code, raw)
	}
	code, dl, raw := playAs(mine, ask(heat, partner.ID, ""))
	if code != 201 || dl.VersionID != heatCopy {
		t.Fatalf("Partner's download: %d %s", code, raw)
	}
	if s, ok := p.tickets.Find(dl.ID, time.Now()); !ok || s.ProfileID != partner.ID || !s.Download() {
		t.Fatalf("the playback's profile: %+v", s)
	}
	if code, _ := send(t, mine, p.srv, subject, "GET", "/api/v1/stream/"+dl.Ticket+"/file", ""); code != 200 {
		t.Errorf("its ticket in the owner's session: %d", code)
	}
	// Its own profile named: as without it. The account's downloads at
	// once (2) count every profile's.
	code, own, raw := playAs(mine, ask(heat, owner, ""))
	if code != 201 {
		t.Fatalf("the owner's own, named: %d %s", code, raw)
	}
	if s, _ := p.tickets.Find(own.ID, time.Now()); s == nil || s.ProfileID != owner {
		t.Errorf("the owner's download's profile: %+v", s)
	}
	if code, a, raw := playAs(mine, ask(heat, partner.ID, "")); code != 409 || a.Type != "stream-limit-reached" {
		t.Errorf("a third at once: %d %s", code, raw)
	}
	post(t, p.srv, "/api/v1/playback/"+own.ID+"/stop", `{}`)
	// Its reports, from the owner's session: Partner's.
	now := time.Now().Unix()
	at := func(d int64) string { return strconv.FormatInt(now+d, 10) }
	if code, body := post(t, p.srv, "/api/v1/playback/"+dl.ID+"/stop", `{}`); code != 204 {
		t.Fatalf("its stop: %d %s", code, body)
	}
	if code, body := post(t, p.srv, "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":1200000,"at":`+at(-60)+`}`); code != 204 {
		t.Fatalf("its late report: %d %s", code, body)
	}
	if st := heatState(t, mine, p.srv); st.PositionMs != 0 {
		t.Errorf("the owner's: %+v", st)
	}
	if code, body := post(t, p.srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("to Partner: %d %s", code, body)
	}
	if st := heatState(t, mine, p.srv); st.PositionMs != 1_200_000 {
		t.Errorf("Partner's: %+v", st)
	}
	// A download names no playback it replaces: Partner's watching goes on.
	watch := startDelivery(t, p.srv, "Laptop", `"delivery":"file"`)
	code, rp, raw := playAs(mine, ask(heat, partner.ID, `,"replaces":"`+watch+`"`))
	if code != 201 {
		t.Fatalf("a download naming a playback it replaces: %d %s", code, raw)
	}
	if code, _ := getAs(t, p.srv, subject, "/api/v1/playback/"+watch); code != 200 {
		t.Errorf("the playback a download named: %d", code)
	}
	post(t, p.srv, "/api/v1/playback/"+rp.ID+"/stop", `{}`)
	post(t, p.srv, "/api/v1/playback/"+watch+"/stop", `{}`)
	// From Partner, the owner's (no PIN yet): taken.
	code, back, raw := playAs(mine, ask(heat, owner, ""))
	if code != 201 {
		t.Fatalf("the owner's, from Partner: %d %s", code, raw)
	}
	post(t, p.srv, "/api/v1/playback/"+back.ID+"/stop", `{}`)
	// A profile with a PIN: switching to it would ask it, so would this.
	p.st.SetPIN(ctx, acct.ID, owner, []byte("hash"))
	if code, a, raw := playAs(mine, ask(heat, owner, "")); code != 403 || a.Type != "pin-required" {
		t.Errorf("the owner's with a PIN, from Partner: %d %s", code, raw)
	}
	// Its own named, PIN or not, and with no profile chosen another's
	// without one.
	p.st.SetPIN(ctx, acct.ID, partner.ID, []byte("hash"))
	code, d2, raw := playAs(mine, ask(heat, partner.ID, ""))
	if code != 201 {
		t.Errorf("its own with a PIN: %d %s", code, raw)
	}
	post(t, p.srv, "/api/v1/playback/"+d2.ID+"/stop", `{}`)
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE profiles SET pin_hash = NULL WHERE id = ?`, partner.ID); err != nil {
		t.Fatal(err)
	}
	picker := device(p.srv)
	if code, body := send(t, picker, p.srv, subject, "GET", "/api/v1/libraries", ""); code != 403 || !strings.Contains(body, "profile-required") {
		t.Fatalf("a session with no profile: %d %s", code, body)
	}
	code, d3, raw := playAs(picker, ask(heat, partner.ID, ""))
	if code != 201 {
		t.Errorf("Partner's, with no profile chosen: %d %s", code, raw)
	}
	if code, a, raw := playAs(picker, ask(heat, owner, "")); code != 403 || a.Type != "pin-required" {
		t.Errorf("the owner's, with no profile chosen: %d %s", code, raw)
	}
	send(t, picker, p.srv, subject, "POST", "/api/v1/playback/"+d3.ID+"/stop", `{}`)

	// Kids mode: Kid's own only. Heat is for 6 and up here, Up has no age.
	if _, err := db.Exec(`INSERT INTO title_ages (kind, tmdb, age) VALUES ('movie', '949', 6)`); err != nil {
		t.Fatal(err)
	}
	ten := 10
	kid, err := p.st.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Kid", Kind: "kids", MaxAge: &ten}, 5)
	if err != nil {
		t.Fatal(err)
	}
	kids := kidsSession(t, p, acct.ID, kid.ID)
	if code, a, raw := playAs(kids, ask(heat, partner.ID, "")); code != 403 || a.Type != "kids-mode" {
		t.Errorf("Partner's, in kids mode: %d %s", code, raw)
	}
	if code, a, raw := playAs(kids, ask(heat, "prof_"+strings.Repeat("a", 26), "")); code != 404 || a.Type != "not-found" {
		t.Errorf("no such profile, in kids mode: %d %s", code, raw)
	}
	if code, _, raw := playAs(kids, ask(up, kid.ID, "")); code != 404 {
		t.Errorf("a title Kid may not see: %d %s", code, raw)
	}
	code, kd, raw := playAs(kids, ask(heat, kid.ID, ""))
	if code != 201 {
		t.Fatalf("Kid's own, in kids mode: %d %s", code, raw)
	}
	report := func(c *http.Client, id, call, body string) int {
		t.Helper()
		code, _ := send(t, c, p.srv, subject, "POST", "/api/v1/playback/"+id+"/"+call, body)
		return code
	}
	if code := report(kids, kd.ID, "progress", `{"positionMs":60000}`); code != 204 {
		t.Errorf("Kid's live progress in kids mode: %d", code)
	}
	if code := report(kids, kd.ID, "stop", `{}`); code != 204 {
		t.Errorf("Kid's stop in kids mode: %d", code)
	}
	if code := report(kids, kd.ID, "progress", `{"positionMs":1800000,"at":`+at(60)+`}`); code != 204 {
		t.Errorf("Kid's late progress in kids mode: %d", code)
	}
	if code := report(kids, kd.ID, "stop", `{"positionMs":1900000,"at":`+at(70)+`}`); code != 204 {
		t.Errorf("Kid's late stop in kids mode: %d", code)
	}
	if st := heatState(t, kids, p.srv); st.PositionMs != 1_900_000 {
		t.Errorf("Kid's place in Heat: %+v", st)
	}
	// Partner's download, from kids mode: unknown, live or late.
	if code := report(kids, dl.ID, "progress", `{"positionMs":1,"at":`+at(0)+`}`); code != 404 {
		t.Errorf("Partner's report from kids mode: %d", code)
	}
	if code := report(kids, dl.ID, "stop", `{"positionMs":1,"at":`+at(0)+`}`); code != 204 {
		t.Errorf("Partner's stop from kids mode (an unknown playback's stop): %d", code)
	}
	// Kid's download, from a standard session: the account's, Kid's still.
	if code := report(mine, kd.ID, "progress", `{"positionMs":2000000,"at":`+at(80)+`}`); code != 204 {
		t.Errorf("Kid's report from Partner's session: %d", code)
	}
	if st := heatState(t, mine, p.srv); st.PositionMs != 1_200_000 {
		t.Errorf("Partner's Heat after Kid's reports: %+v", st)
	}
	if st := heatState(t, kids, p.srv); st.PositionMs != 2_000_000 {
		t.Errorf("Kid's place in Heat, reported from Partner's session: %+v", st)
	}
	// On a kids profile out of kids mode (no login noted), the same.
	if code, body := post(t, p.srv, "/api/v1/profiles/"+kid.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("to Kid: %d %s", code, body)
	}
	if code, a, raw := playAs(mine, ask(heat, partner.ID, "")); code != 403 || a.Type != "kids-mode" {
		t.Errorf("Partner's, from a kids profile: %d %s", code, raw)
	}
}

// otherAccount is another account's ID, made now.
func otherAccount(t *testing.T, p *played) string {
	t.Helper()
	getAs(t, p.srv, "other-subject", "/api/v1/me")
	acct, err := p.st.AccountBySubject(context.Background(), "other-subject")
	if err != nil {
		t.Fatal(err)
	}
	return acct.ID
}

// kidsSession is a new device's session of the test account, in kids mode
// on kid.
func kidsSession(t *testing.T, p *played, accountID, kid string) *http.Client {
	t.Helper()
	ctx := context.Background()
	before, _ := p.st.Sessions(ctx, accountID)
	c := device(p.srv)
	send(t, c, p.srv, subject, "GET", "/api/v1/me", "")
	after, _ := p.st.Sessions(ctx, accountID)
	var id string
	for _, s := range after {
		if !slices.ContainsFunc(before, func(b *store.Session) bool { return b.ID == s.ID }) {
			id = s.ID
		}
	}
	if id == "" {
		t.Fatal("no new session")
	}
	login, _, err := p.st.CreateLogin(ctx, subject, nil, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p.st.SetLoginKids(ctx, login.ID, kid)
	p.st.SetSessionLogin(ctx, id, login.ID)
	p.st.SetActiveProfile(ctx, id, accountID, kid)
	return c
}

// A converted download whose conversion failed (its ffmpeg run ended with
// an error, made again by nothing under its ticket): it ends, its
// transcode freed at once rather than after its 24 hours, and its read
// is refused as an ended ticket's (no detail), for the app to make a new
// play; a segment only late is busy, the download kept.
func TestDownloadConversionFailed(t *testing.T) {
	var tmpl string
	p := playedServer(t, options{template: &tmpl, maxTranscodes: 1})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	code, conv, raw := play(t, p.srv, `{"titleId":"title_movie_tmdb_949","purpose":"download","delivery":"transcode","transcode":{"maxHeight":720}}`)
	if code != 201 || conv.Protocol != "hls" || p.tickets.Transcodes() != 1 {
		t.Fatalf("a converted download: %d %s", code, raw)
	}
	mine := client(p.srv, subject)
	seg := func() (int, string) {
		t.Helper()
		return send(t, mine, p.srv, subject, "GET", "/api/v1/stream/"+conv.Ticket+"/seg0.ts", "")
	}
	if code, body := seg(); code != 200 || body != tsSegment {
		t.Fatalf("its segment: %d %q", code, body)
	}
	setErr := func(why string) {
		p.maker.mu.Lock()
		p.maker.segErr = &delivery.Refusal{Status: 503, Problem: wire.ProblemServerBusy, Why: why}
		p.maker.mu.Unlock()
	}
	setErr("segment-late")
	if code, body := seg(); code != 503 || !strings.Contains(body, "server-busy") {
		t.Errorf("a segment late: %d %s", code, body)
	}
	if _, ok := p.tickets.Find(conv.ID, time.Now()); !ok {
		t.Fatal("a download ended by a segment late")
	}
	setErr("maker-failed")
	if code, body := seg(); code != 404 || !strings.Contains(body, `"ticket-refused"`) || strings.Contains(body, "ended-by-admin") {
		t.Errorf("its conversion failed: %d %s", code, body)
	}
	if _, ok := p.tickets.Find(conv.ID, time.Now()); ok {
		t.Error("a download whose conversion failed still live")
	}
	if n := p.tickets.Transcodes(); n != 0 {
		t.Errorf("transcodes held: %d", n)
	}
	// Watching's conversions are as they were: busy, kept.
	p.maker.mu.Lock()
	p.maker.segErr = nil
	p.maker.mu.Unlock()
	code, watch, raw := play(t, p.srv, `{"titleId":"title_movie_tmdb_949","delivery":"transcode","transcode":{"videoCodec":"h264"}}`)
	if code != 201 {
		t.Fatalf("a conversion to watch: %d %s", code, raw)
	}
	setErr("maker-failed")
	if code, _ := send(t, mine, p.srv, subject, "GET", "/api/v1/stream/"+watch.Ticket+"/seg0.ts", ""); code != 503 {
		t.Errorf("watching's conversion failed: %d", code)
	}
	if _, ok := p.tickets.Find(watch.ID, time.Now()); !ok {
		t.Error("watching's playback ended by its failed conversion")
	}
}

// A converted download whose conversion failed before any of its
// segments was served counts in no day: the app's new play isn't refused
// for a download that brought nothing. One that served some counts.
func TestDownloadConversionFailedFirstCountsInNoDay(t *testing.T) {
	var tmpl string
	p := playedServer(t, options{template: &tmpl, maxTranscodes: 1})
	downloadsOn(t, p.st, tmpl, 2, 1, 0)
	mine := client(p.srv, subject)
	body := `{"titleId":"title_movie_tmdb_949","purpose":"download","delivery":"transcode","transcode":{"maxHeight":720}}`
	setErr := func(err error) {
		p.maker.mu.Lock()
		p.maker.segErr = err
		p.maker.mu.Unlock()
	}
	failed := &delivery.Refusal{Status: 503, Problem: wire.ProblemServerBusy, Why: "maker-failed"}
	code, conv, raw := play(t, p.srv, body)
	if code != 201 {
		t.Fatalf("a converted download: %d %s", code, raw)
	}
	setErr(failed)
	if code, _ := send(t, mine, p.srv, subject, "GET", "/api/v1/stream/"+conv.Ticket+"/seg0.ts", ""); code != 404 {
		t.Fatalf("its conversion failed at once: %d", code)
	}
	setErr(nil)
	code, again, raw := play(t, p.srv, body)
	if code != 201 {
		t.Fatalf("the new play, the first having brought nothing: %d %s", code, raw)
	}
	if code, _ := send(t, mine, p.srv, subject, "GET", "/api/v1/stream/"+again.Ticket+"/seg0.ts", ""); code != 200 {
		t.Fatalf("its segment: %d", code)
	}
	setErr(failed)
	if code, _ := send(t, mine, p.srv, subject, "GET", "/api/v1/stream/"+again.Ticket+"/seg0.ts", ""); code != 404 {
		t.Fatalf("its conversion failed later: %d", code)
	}
	setErr(nil)
	if code, _, raw := play(t, p.srv, body); code == 201 {
		t.Errorf("a play past the day's one, the one before having served some: %s", raw)
	}
}
