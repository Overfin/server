package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// wishes reads the tracks a title's next playback starts with, as its
// page says them.
func wishes(t *testing.T, p *played, title string) (audio, subtitles string) {
	t.Helper()
	var page titlePage
	if code := get(t, p.srv, "/api/v1/titles/"+title, &page); code != 200 || page.Wishes == nil {
		t.Fatalf("%s: %d, wishes %+v", title, code, page.Wishes)
	}
	return page.Wishes.Audio, page.Wishes.Subtitles
}

// Tracks chosen while watching are kept by language for the title: its
// next playbacks start with them, on any device. Heat's copy: a1 English
// E-AC-3, a2 French AAC; s3 French SubRip.
func TestChooseTracks(t *testing.T) {
	p := playedServer(t, options{})
	id := startDelivery(t, p.srv, "tv", `"delivery":"remux","mediaType":"video/mp4"`)
	tracks := "/api/v1/playback/" + id + "/tracks"

	if code, body := put(t, p.srv, "PUT", tracks, `{"audioTrack":"a2"}`); code != http.StatusNoContent {
		t.Fatalf("audio a2: %d %s", code, body)
	}
	if audio, _ := wishes(t, p, "title_movie_tmdb_949"); audio != "fr" {
		t.Errorf("audio after a2: %q, want fr", audio)
	}
	if code, body := put(t, p.srv, "PUT", tracks, `{"subtitleTrack":"s3"}`); code != http.StatusNoContent {
		t.Fatalf("subtitles s3: %d %s", code, body)
	}
	if _, subs := wishes(t, p, "title_movie_tmdb_949"); subs != "fr" {
		t.Errorf("subtitles after s3: %q, want fr", subs)
	}
	// "" is no subtitles, kept as such.
	if code, body := put(t, p.srv, "PUT", tracks, `{"subtitleTrack":""}`); code != http.StatusNoContent {
		t.Fatalf("no subtitles: %d %s", code, body)
	}
	if audio, subs := wishes(t, p, "title_movie_tmdb_949"); subs != "" || audio != "fr" {
		t.Errorf("after none: audio %q subtitles %q, want fr and none", audio, subs)
	}
	// Another title keeps nothing of Heat's.
	if audio, _ := wishes(t, p, "title_movie_tmdb_14160"); audio == "fr" {
		t.Errorf("Up took Heat's audio")
	}

	// A track the copy doesn't have changes nothing; malformed ones and an
	// empty request are refused; an unknown playback is not found.
	if code, _ := put(t, p.srv, "PUT", tracks, `{"audioTrack":"a9"}`); code != http.StatusNoContent {
		t.Errorf("unknown track a9: %d", code)
	}
	if audio, _ := wishes(t, p, "title_movie_tmdb_949"); audio != "fr" {
		t.Errorf("audio after a9: %q, want fr still", audio)
	}
	for _, body := range []string{`{}`, `{"audioTrack":"s3"}`, `{"audioTrack":""}`, `{"subtitleTrack":"a1"}`,
		`{"audioTrack":"a01"}`, `{"audioTrack":"x"}`, `{"audioTrack":"a1","extra":1}`, `not json`} {
		if code, _ := put(t, p.srv, "PUT", tracks, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, code)
		}
	}
	if code, _ := put(t, p.srv, "PUT", "/api/v1/playback/"+id+"x/tracks", `{"audioTrack":"a1"}`); code != http.StatusNotFound {
		t.Errorf("unknown playback: %d, want 404", code)
	}
}

// Tracks chosen while watching an episode are kept for its series: the
// series' page and its next episode start with them.
func TestChooseTracksOnEpisode(t *testing.T) {
	p := playedServer(t, options{})
	ctx := context.Background()
	st := p.st
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	n := func(i int) *int { return &i }
	films := id(0xf1)
	if err := st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(10), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399", LibraryID: films},
		{ID: id(11), Kind: "season", Name: "S1", SortName: "s", SeriesID: id(10), SeasonNumber: n(1), LibraryID: films},
		{ID: id(12), Kind: "episode", Name: "E1", SortName: "e1", SeriesID: id(10), SeasonID: id(11), SeasonNumber: n(1), EpisodeNumber: n(1), LibraryID: films},
		{ID: id(13), Kind: "episode", Name: "E2", SortName: "e2", SeriesID: id(10), SeasonID: id(11), SeasonNumber: n(1), EpisodeNumber: n(2), LibraryID: films},
	}, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
	now := time.Now()
	det, _ := json.Marshal(store.TitleDetails{Seasons: []store.SeasonInfo{{Number: 1, EpisodeCount: 2}}})
	st.SetTitleDetails(ctx, store.Title{Kind: "series", TMDB: "1399", Name: "Le Trône de fer", Year: 2011}, det, now)
	st.SetSeason(ctx, "1399", store.Season{Number: 1, Name: "Saison 1", Episodes: []store.Episode{
		{Number: 1, Name: "L'hiver vient", AirDate: "2011-04-17"}, {Number: 2, Name: "La route", AirDate: "2011-04-24"}}}, now)
	// Each episode's copy as Heat's (a1 English, a2 French).
	heat, err := st.ItemCopies(ctx, id(1))
	if err != nil || len(heat) != 1 {
		t.Fatal(heat, err)
	}
	ic := heat[0]
	for i, cid := range []string{"vepisodeoneepisodeoneepisod", "vepisodetwoepisodetwoepisod"} {
		c := ic
		c.CopyID, c.ItemID, c.SourceID = cid, id(12+i), id(12+i)
		c.Fingerprint, c.ETag, c.PreviewLayout = "x1-"+strings.Repeat(string(rune('d'+i)), 32), "episodeetagepisodeetag"+fmt.Sprint(i), nil
		if err := st.PutCopy(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	code, body := post(t, p.srv, "/api/v1/playback", `{"titleId":"title_series_tmdb_1399_s1_e1","versionId":"vepisodeoneepisodeoneepisod",`+
		`"delivery":"remux","mediaType":"video/mp4","device":"tv"}`)
	if code != http.StatusCreated {
		t.Fatalf("play E1: %d %s", code, body)
	}
	var a struct{ ID string }
	json.Unmarshal([]byte(body), &a)
	if code, body := put(t, p.srv, "PUT", "/api/v1/playback/"+a.ID+"/tracks", `{"audioTrack":"a2","subtitleTrack":"s3"}`); code != http.StatusNoContent {
		t.Fatalf("choose: %d %s", code, body)
	}
	for _, title := range []string{"title_series_tmdb_1399_s1_e2", "title_series_tmdb_1399_s1_e1"} {
		if audio, subs := wishes(t, p, title); audio != "fr" || subs != "fr" {
			t.Errorf("%s: audio %q subtitles %q, want the series' fr and fr", title, audio, subs)
		}
	}
}

// The profile's subtitles: a language its next playbacks start with when
// nothing else was chosen for the title; "" for none; anything but a
// language tag refused.
func TestSetSubtitles(t *testing.T) {
	p := playedServer(t, options{})
	if code, body := put(t, p.srv, "PUT", "/api/v1/me/subtitles", `{"language":"fr"}`); code != http.StatusNoContent {
		t.Fatalf("fr: %d %s", code, body)
	}
	if _, subs := wishes(t, p, "title_movie_tmdb_14160"); subs != "fr" {
		t.Errorf("Up's subtitles: %q, want fr", subs)
	}
	if code, _ := put(t, p.srv, "PUT", "/api/v1/me/subtitles", `{"language":""}`); code != http.StatusNoContent {
		t.Errorf("none: %d", code)
	}
	if _, subs := wishes(t, p, "title_movie_tmdb_14160"); subs != "" {
		t.Errorf("Up's subtitles after none: %q", subs)
	}
	for _, body := range []string{`{"language":"not a tag"}`, `{"language":"<b>"}`, `{"language":1}`, `{}x`} {
		if code, _ := put(t, p.srv, "PUT", "/api/v1/me/subtitles", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, code)
		}
	}
}

// Tracks chosen while watching a download's copy from the device are told
// on the download's playback, as its reports are: kept by language for
// the profile that downloaded, its play ended or not, for 30 days, from
// any session of the account; another account's is unknown.
func TestChooseTracksOnDownload(t *testing.T) {
	var tmpl, dbPath string
	p := playedServer(t, options{template: &tmpl, dbPath: &dbPath})
	downloadsOn(t, p.st, tmpl, 2, 0, 0)
	ctx := context.Background()
	_, dl, raw := play(t, p.srv, heatDownload)
	if dl.ID == "" {
		t.Fatalf("download: %s", raw)
	}
	tracks := "/api/v1/playback/" + dl.ID + "/tracks"
	// Under way.
	if code, body := put(t, p.srv, "PUT", tracks, `{"audioTrack":"a2"}`); code != http.StatusNoContent {
		t.Fatalf("audio a2 while downloading: %d %s", code, body)
	}
	if audio, _ := wishes(t, p, "title_movie_tmdb_949"); audio != "fr" {
		t.Errorf("audio after a2: %q, want fr", audio)
	}
	// Downloaded: its play ended.
	mine := client(p.srv, subject)
	if code, body := send(t, mine, p.srv, subject, "POST", "/api/v1/playback/"+dl.ID+"/stop", `{}`); code != 204 {
		t.Fatalf("the download's stop: %d %s", code, body)
	}
	if code, body := put(t, p.srv, "PUT", tracks, `{"subtitleTrack":"s3"}`); code != http.StatusNoContent {
		t.Fatalf("subtitles s3, downloaded: %d %s", code, body)
	}
	if _, subs := wishes(t, p, "title_movie_tmdb_949"); subs != "fr" {
		t.Errorf("subtitles after s3: %q, want fr", subs)
	}
	// From another device, on another profile: kept for the profile that
	// downloaded, not the one on.
	acct, _ := p.st.AccountBySubject(ctx, subject)
	two, _ := p.st.AddProfile(ctx, acct.ID, store.NewProfile{Name: "Two", Kind: "standard"}, 5)
	other := device(p.srv)
	if code, body := send(t, other, p.srv, subject, "POST", "/api/v1/profiles/"+two.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("to Two: %d %s", code, body)
	}
	if code, body := send(t, other, p.srv, subject, "PUT", tracks, `{"audioTrack":"a1"}`); code != http.StatusNoContent {
		t.Fatalf("from another device: %d %s", code, body)
	}
	if audio, _ := wishes(t, p, "title_movie_tmdb_949"); audio != "en" {
		t.Errorf("the owner's audio, told from another device: %q, want en", audio)
	}
	// Malformed: refused as any; another account's: unknown.
	if code, _ := put(t, p.srv, "PUT", tracks, `{"audioTrack":"x"}`); code != http.StatusBadRequest {
		t.Errorf("malformed: %d", code)
	}
	if code, _ := send(t, client(p.srv, "other-subject"), p.srv, "other-subject", "PUT", tracks, `{"audioTrack":"a2"}`); code != http.StatusNotFound {
		t.Errorf("another account's: %d", code)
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
	if code, _ := put(t, p.srv, "PUT", tracks, `{"audioTrack":"a2"}`); code != http.StatusGone {
		t.Errorf("past 30 days: %d", code)
	}
	if audio, _ := wishes(t, p, "title_movie_tmdb_949"); audio != "en" {
		t.Errorf("audio past 30 days: %q, want en still", audio)
	}
}
