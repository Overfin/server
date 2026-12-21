package api_test

import (
	"database/sql"
	"strconv"
	"testing"
	"time"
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
