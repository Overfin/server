package api_test

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/store"
)

// MSFP Media playing 6: late reports are taken "while now is at most the
// time of the play plus 30 days, that last second included". The play is
// kept in whole seconds: in the second that is its play plus 30 days, a
// late report (and a chooseTracks) is still taken.
func TestDownloadLateLastSecond(t *testing.T) {
	var tmpl, dbPath string
	p := playedServer(t, options{template: &tmpl, dbPath: &dbPath})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	mine := client(p.srv, subject)
	_, dl, raw := play(t, p.srv, heatDownload)
	if dl.ID == "" {
		t.Fatalf("download: %s", raw)
	}
	send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/stop", `{}`)
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// A moment into a second, so the requests are answered within it.
	for ns := time.Now().Nanosecond(); ns < 200e6 || ns > 500e6; ns = time.Now().Nanosecond() {
		time.Sleep(5 * time.Millisecond)
	}
	now := time.Now().Unix()
	if _, err := db.Exec(`UPDATE download_plays SET played_at = ? WHERE id = ?`, now-30*86400, dl.ID); err != nil {
		t.Fatal(err)
	}
	code, body := send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/progress",
		`{"positionMs":1200000,"at":`+strconv.FormatInt(now, 10)+`}`)
	tcode, tbody := send(t, mine, p.srv, subject, "PUT", "/api/v1/playback/"+dl.ID+"/tracks", `{"subtitleTrack":""}`)
	if time.Now().Unix() != now {
		t.Skip("crossed into the next second")
	}
	if code != 204 {
		t.Errorf("a late progress in the play's last second of 30 days: %d %s", code, body)
	}
	if tcode != 204 {
		t.Errorf("chooseTracks in the play's last second of 30 days: %d %s", tcode, tbody)
	}
}

// Past its 30 days a download's late report is answered as for any ended
// playback (MSFP Media playing 6): 410 to progress, stop unchanged; once
// the janitor has trimmed its record, as any playback unknown (404 to
// progress, stop unchanged), from a session with no profile chosen too
// (an app on its profile picker, which may report on downloads), never
// asked to choose one.
func TestDownloadLateAfterTrim(t *testing.T) {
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
	send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/stop", `{}`)
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE download_plays SET played_at = played_at - 31 * 86400`); err != nil {
		t.Fatal(err)
	}
	at := strconv.FormatInt(time.Now().Unix(), 10)
	// From another profile's device (the account's: may report on it).
	two, _ := p.st.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Two", Kind: "standard"}, 5)
	other := device(p.srv)
	send(t, other, p.srv, subject, "POST", "/api/v1/profiles/"+two.ID+"/activate", `{}`)
	if code, body := send(t, other, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":1,"at":`+at+`}`); code != 410 {
		t.Errorf("past 30 days, before the trim: %d %s", code, body)
	}
	// The janitor's trim (overfin.go).
	if err := p.st.TrimDownloadPlays(ctx, time.Now().Add(-wire.LateReports)); err != nil {
		t.Fatal(err)
	}
	if code, body := send(t, other, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":1,"at":`+at+`}`); code != 404 {
		t.Errorf("past 30 days, after the trim: %d %s", code, body)
	}
	// An app on its profile picker: no profile chosen (the owner has a PIN).
	p.st.SetPIN(ctx, acct.ID, ownerOf(t, p.st, acct.ID), []byte("hash"))
	picker := device(p.srv)
	if code, body := send(t, picker, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/stop", `{"positionMs":1,"at":`+at+`}`); code != 204 {
		t.Errorf("a stop past 30 days, no profile chosen: %d %s", code, body)
	}
	if code, body := send(t, picker, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":1,"at":`+at+`}`); code != 404 || strings.Contains(body, "profile-required") {
		t.Errorf("a progress past 30 days, no profile chosen: %d %s", code, body)
	}
}

// Calls may cross (MSFP Media playing 5): a late progress resent after
// its stop, with the same at, arrives after the stop finished the
// viewing. The finished viewing stays finished: the title doesn't come
// back to Continue Watching at the progress's position.
func TestDownloadLateEqualAtAfterStop(t *testing.T) {
	var tmpl string
	p := playedServer(t, options{template: &tmpl})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	mine := client(p.srv, subject)
	_, dl, raw := play(t, p.srv, heatDownload)
	if dl.ID == "" {
		t.Fatalf("download: %s", raw)
	}
	send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/stop", `{}`)
	at := strconv.FormatInt(time.Now().Unix()-600, 10)
	if code, body := send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/stop", `{"positionMs":4900000,"at":`+at+`}`); code != 204 {
		t.Fatalf("a late stop: %d %s", code, body)
	}
	if code, body := send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":1200000,"at":`+at+`}`); code != 204 {
		t.Fatalf("the crossing progress: %d %s", code, body)
	}
	if st := heatState(t, mine, p.srv); !st.Played || st.PositionMs != 0 {
		t.Errorf("after a stop and a progress of the same at: %+v", st)
	}
}

// A late report's at may be up to 5 minutes after the server's clock (a
// device's clock ahead, MSFP Media playing 3). Watching on the site right
// after, the live playback's reports are the title's latest play: where
// the profile is follows them, not the download's report "from the
// future".
func TestDownloadLateFutureAtVsLive(t *testing.T) {
	var tmpl string
	p := playedServer(t, options{template: &tmpl})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	mine := client(p.srv, subject)
	_, dl, raw := play(t, p.srv, heatDownload)
	if dl.ID == "" {
		t.Fatalf("download: %s", raw)
	}
	send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/stop", `{}`)
	ahead := strconv.FormatInt(time.Now().Unix()+240, 10)
	if code, body := send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/progress", `{"positionMs":1200000,"at":`+ahead+`}`); code != 204 {
		t.Fatalf("a late progress, the device's clock ahead: %d %s", code, body)
	}
	watch := startDelivery(t, p.srv, "Laptop", `"delivery":"file"`)
	post(t, p.srv, "/api/v1/playback/"+watch+"/progress", `{"positionMs":2000000}`)
	if st := heatState(t, mine, p.srv); st.PositionMs != 2_000_000 {
		t.Errorf("watched on the site after the download's report: %+v", st)
	}
}
