package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
	"github.com/overfin/server/internal/tmdb"
)

// The logos kept before they were taken only in their language are
// checked again with TMDB, once, on a French server: the English one
// becomes the French one, else the one without text, else none; the other
// language's texts get theirs; a title TMDB fails on stays for later, an
// hour on, one it doesn't know is taken off; then the list is empty.
func TestLogosCheckedAgain(t *testing.T) {
	ctx := context.Background()
	path := storetest.Path(t)
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(ctx, path, box)
	if err != nil {
		t.Fatal(err)
	}
	st.SetLanguages(ctx, []string{"fr-CA", "en-CA"}, "fr-CA")
	st.SetTMDBLanguage(ctx, "fr-CA")
	// As the titles' keeper kept them, an English logo where French had
	// none.
	for _, a := range []struct{ kind, tmdb, logo string }{
		{"movie", "550988", "/freeguy123.png"}, // TMDB has a French one now
		{"series", "1399", "/gotenglish.png"},  // one without text
		{"movie", "600", "/onlyeng123.png"},    // only English
		{"movie", "700", "/failing123.png"},    // TMDB fails on it
		{"movie", "404", "/unknown123.png"},    // TMDB doesn't know it
	} {
		target := store.ArtworkTarget{Kind: a.kind, TMDB: a.tmdb}
		images := map[string]map[string]string{target.Key(): {"logo": a.logo, "poster": "/poster1234.jpg"}}
		if err := st.SetArtwork(ctx, target, images, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// Its English texts were kept without a logo.
	st.SetTitleTexts(ctx, "en-CA", store.Title{Kind: "movie", TMDB: "550988", Name: "Free Guy"}, []byte(`{}`), "", time.Now())
	st.Close()
	// Migration 066 again, now that there are logos to list.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER catalog_genre_counts_item_insert; DROP TRIGGER catalog_genre_counts_item_delete; DROP TRIGGER catalog_genre_counts_item_update; DROP TRIGGER catalog_genre_counts_details_insert; DROP TRIGGER catalog_genre_counts_details_update; DROP TRIGGER catalog_genre_counts_details_delete; DROP TABLE catalog_genre_counts; DROP TABLE catalog_genre_titles; DROP TRIGGER title_cast_insert; DROP TRIGGER title_cast_update; DROP TRIGGER title_cast_delete; DROP TABLE title_cast; DROP TRIGGER catalog_items_latest_insert; DROP TRIGGER catalog_items_latest_update; DROP TRIGGER catalog_items_latest_delete; DROP TRIGGER title_history_latest_insert; DROP TRIGGER title_history_latest_update; DROP TRIGGER title_history_latest_delete; DROP INDEX catalog_items_by_latest; ALTER TABLE catalog_items DROP COLUMN list_latest; DROP TRIGGER search_titles_insert; DROP TRIGGER search_titles_update; DROP TRIGGER search_titles_delete; DROP TRIGGER search_edits_insert; DROP TRIGGER search_edits_update; DROP TRIGGER search_edits_delete; DROP TRIGGER search_items_insert; DROP TRIGGER search_items_update; DROP TRIGGER search_items_delete; ALTER TABLE catalog_items DROP COLUMN search_own; DROP TABLE search_names; DROP TABLE search_keys; DROP TRIGGER catalog_items_list_insert; DROP TRIGGER catalog_items_list_update; DROP TRIGGER catalog_titles_list_insert; DROP TRIGGER catalog_titles_list_update; DROP TRIGGER catalog_titles_list_delete; DROP INDEX catalog_items_by_name; DROP INDEX catalog_items_by_added; DROP INDEX catalog_items_by_date; DROP INDEX catalog_items_by_rating; ALTER TABLE catalog_items DROP COLUMN list_name; ALTER TABLE catalog_items DROP COLUMN list_date; ALTER TABLE catalog_items DROP COLUMN list_rating; ALTER TABLE catalog_items ADD COLUMN primary_tag TEXT; ALTER TABLE catalog_items ADD COLUMN backdrop_tag TEXT; ALTER TABLE catalog_items ADD COLUMN thumb_tag TEXT; ALTER TABLE catalog_items ADD COLUMN video TEXT; ALTER TABLE catalog_items RENAME COLUMN matched_tmdb TO jellyfin_tmdb; DROP TABLE copy_keyframes; DROP TABLE index_departed; DROP TABLE index_files; DROP TABLE IF EXISTS jellyfin_files; DROP TABLE libraries; CREATE TABLE catalog_libraries (id TEXT PRIMARY KEY, position INTEGER NOT NULL, item TEXT NOT NULL) STRICT; DROP TABLE file_marks; DROP TABLE title_fix_files; DROP TABLE title_fixes; CREATE TABLE title_overrides (item_id TEXT PRIMARY KEY REFERENCES catalog_items(id) ON DELETE CASCADE, tmdb TEXT NOT NULL, set_at INTEGER NOT NULL) STRICT; CREATE TABLE seerr_users (account_id TEXT PRIMARY KEY, seerr_id INTEGER NOT NULL, created_at INTEGER NOT NULL) STRICT; CREATE TABLE requests (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, profile_id TEXT NOT NULL, title TEXT NOT NULL, seasons TEXT, seerr_id INTEGER NOT NULL, status TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL) STRICT; ALTER TABLE catalog_titles ADD COLUMN status INTEGER NOT NULL DEFAULT 0; DROP TABLE copy_segments; DROP TABLE copy_probe_failed; DROP TABLE copy_probes; DROP TABLE catalog_copies; DROP TRIGGER title_changes_ids_insert; DROP TRIGGER title_changes_ids_update; DROP TRIGGER title_changes_ids_delete; DROP TRIGGER title_changes_episode_imdb_insert; DROP TRIGGER title_changes_episode_imdb_update; DROP TRIGGER title_changes_episode_imdb_delete; DROP TRIGGER title_changes_with_insert; DROP TRIGGER title_changes_with_delete; DROP TRIGGER title_changes_with_update; DROP TABLE logos_to_check; DROP TABLE collections_to_find; DROP TABLE collections;
		DROP INDEX catalog_titles_collection; ALTER TABLE catalog_titles DROP COLUMN collection; DROP TABLE title_history; DROP TABLE title_edits; DROP TABLE title_uploads; DROP TABLE title_matches; DROP TABLE catalog_title_keywords; ALTER TABLE catalog_items DROP COLUMN audio_languages; ALTER TABLE profiles DROP COLUMN audio_language; DROP TABLE title_tracks; CREATE TABLE catalog_genres (item_id TEXT); CREATE TABLE catalog_studios (item_id TEXT); CREATE TABLE catalog_tags (item_id TEXT); CREATE TABLE catalog_people (item_id TEXT); DROP TABLE wishes; DROP TABLE wish_states; DROP TABLE wish_turns; DROP TABLE wish_arrivals; DROP TABLE wish_off; DROP INDEX catalog_episodes_tmdb; DROP INDEX own_episodes_tmdb; DROP INDEX catalog_episodes_tmdb_id; ALTER TABLE catalog_episodes DROP COLUMN tmdb_id; DROP INDEX profile_titles_title; DROP TABLE series_orders; DROP TABLE own_episodes; DROP TABLE catalog_list_genres; ALTER TABLE catalog_items DROP COLUMN shown_season; ALTER TABLE catalog_items DROP COLUMN shown_episode; DROP INDEX catalog_titles_imdb; DROP INDEX catalog_titles_tvdb; ALTER TABLE catalog_titles DROP COLUMN imdb; ALTER TABLE catalog_titles DROP COLUMN tvdb; ALTER TABLE catalog_titles DROP COLUMN wikidata; DROP TABLE episode_imdb; DROP INDEX catalog_titles_poster; DROP INDEX catalog_titles_backdrop; DROP INDEX catalog_seasons_poster; DROP TABLE device_codes; DROP INDEX sessions_by_login; ALTER TABLE sessions DROP COLUMN login_id; ALTER TABLE users DROP COLUMN setup_pending; ALTER TABLE users DROP COLUMN unverified; DROP TRIGGER title_changes_insert; DROP TRIGGER title_changes_delete; DROP TRIGGER title_changes_update; DROP TABLE title_changes; ALTER TABLE catalog_items DROP COLUMN audio_tags; ALTER TABLE catalog_items DROP COLUMN subtitle_tags; DROP TABLE remote_playbacks; DROP TABLE federation_libraries; DROP TABLE peer_sent; DROP TABLE peer_titles_staged; DROP TABLE peer_titles; DROP TABLE peer_offers; DROP TABLE peer_wants; DROP TABLE pairing_codes; DROP TABLE msfp_server; DROP TABLE peers; DROP TABLE forgotten_peers; DROP TABLE panel_account; DROP TRIGGER revoked_logins_delete; DROP TABLE revoked_logins; DROP TABLE episode_frames; DROP TRIGGER access_changes_profile; DROP TRIGGER access_changes_profile_gone; DROP TRIGGER access_changes_account; DROP TRIGGER access_changes_template; DROP TRIGGER access_changes_template_gone; DROP TRIGGER access_changes_category; DROP TRIGGER access_changes_category_gone; DROP TRIGGER access_changes_session; DROP TRIGGER access_changes_country; DROP TRIGGER access_changes_country_changed; DROP TRIGGER access_changes_country_gone; DROP TABLE access_changes; ALTER TABLE catalog_titles DROP COLUMN list_language; ALTER TABLE catalog_titles DROP COLUMN list_votes; DROP TABLE departures; DROP INDEX catalog_items_range_of; ALTER TABLE catalog_items DROP COLUMN range_of; DROP TABLE title_ranks; DROP TABLE not_interested; DROP TABLE preview_files; DROP TABLE previews_unused; DROP TABLE previews_failed; ALTER TABLE catalog_episodes DROP COLUMN rating; ALTER TABLE catalog_episodes DROP COLUMN votes; ALTER TABLE catalog_episodes DROP COLUMN people; ALTER TABLE catalog_items DROP COLUMN video; ALTER TABLE catalog_items DROP COLUMN picture; DROP TABLE tmdb_gone; DROP TABLE msfp_groups; ALTER TABLE catalog_episodes DROP COLUMN name_en; DROP TABLE special_keys; DROP TABLE login_kids; ALTER TABLE profile_titles DROP COLUMN played_at; ALTER TABLE logins DROP COLUMN by_code; DROP INDEX users_by_email_key; ALTER TABLE users DROP COLUMN email_key; ALTER TABLE catalog_episodes DROP COLUMN left_out; DROP TABLE history_copies_kept; DROP TABLE forgets_pending; ALTER TABLE profiles ADD COLUMN theme TEXT; DROP TABLE own_specials; ALTER TABLE account_templates DROP COLUMN max_downloads; ALTER TABLE account_templates DROP COLUMN downloads_per_day; ALTER TABLE account_templates DROP COLUMN download_kbps; DROP TABLE download_starts; DROP TABLE download_plays; DROP TABLE playback_events; CREATE TABLE profile_imports (profile_id TEXT PRIMARY KEY, imported_at INTEGER NOT NULL) STRICT; PRAGMA user_version = 65`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if st, err = store.Open(ctx, path, box); err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var failing atomic.Bool
	failing.Store(true)
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		lang := r.URL.Query().Get("include_image_language")
		switch {
		case r.URL.Path == "/3/movie/550988/images" && lang == "fr,null":
			io.WriteString(w, `{"id":550988,"logos":[{"file_path":"/nolang1234.png","iso_639_1":null},{"file_path":"/hommelibre.png","iso_639_1":"fr"}]}`)
		case r.URL.Path == "/3/movie/550988/images" && lang == "en,null":
			io.WriteString(w, `{"id":550988,"logos":[{"file_path":"/freeguy123.png","iso_639_1":"en"}]}`)
		case r.URL.Path == "/3/tv/1399/images" && lang == "fr,null":
			io.WriteString(w, `{"id":1399,"logos":[{"file_path":"/gotnolang1.png","iso_639_1":null}]}`)
		case r.URL.Path == "/3/movie/600/images" && lang == "fr,null":
			io.WriteString(w, `{"id":600,"logos":[]}`)
		case r.URL.Path == "/3/movie/700/images" && lang == "fr,null" && !failing.Load():
			io.WriteString(w, `{"id":700,"logos":[{"file_path":"/failfixed1.png","iso_639_1":"fr"}]}`)
		case r.URL.Path == "/3/movie/700/images":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	client, err := tmdb.New(srv.URL+"/3", "eyJhbGciOiJIUzI1NiJ9.eyJ0ZXN0Ijp0cnVlfQ.test-signature-for-overfin")
	if err != nil {
		t.Fatal(err)
	}
	logos := &Logos{Store: st, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Source: func(language string) LogoSource {
		c := *client
		c.Language = func() string { return language }
		return &c
	}}

	done, err := logos.Once(ctx)
	if err != nil || done {
		t.Fatalf("first pass: %v %v", done, err)
	}
	keys := []string{"movie/tmdb/550988", "series/tmdb/1399", "movie/tmdb/600", "movie/tmdb/700", "movie/tmdb/404"}
	art, err := st.Artwork(ctx, keys)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"movie/tmdb/550988": "/hommelibre.png",
		"series/tmdb/1399":  "/gotnolang1.png",
		"movie/tmdb/600":    "",
		"movie/tmdb/700":    "/failing123.png", // kept as it was, for later
		"movie/tmdb/404":    "/unknown123.png", // the titles' keeper's business
	} {
		if got := art[key]["logo"]; got != want {
			t.Errorf("%s: logo %q, want %q", key, got, want)
		}
		if art[key]["poster"] != "/poster1234.jpg" {
			t.Errorf("%s: poster %q", key, art[key]["poster"])
		}
	}
	// In English, the English logo; in French, the French one.
	infos, err := st.TitleInfos(ctx, []string{"movie/tmdb/550988"}, "2026-10-28", "en-CA")
	if err != nil || infos["movie/tmdb/550988"].Logo != "/freeguy123.png" {
		t.Errorf("in English: %+v %v", infos["movie/tmdb/550988"], err)
	}
	infos, err = st.TitleInfos(ctx, []string{"movie/tmdb/550988"}, "2026-10-28", "")
	if err != nil || infos["movie/tmdb/550988"].Logo != "/hommelibre.png" {
		t.Errorf("in French: %+v %v", infos["movie/tmdb/550988"], err)
	}
	// The new logo may be served, the old one no more.
	if keys, _ := st.ImageTitles(ctx, "logo", "/hommelibre.png", 10); len(keys) != 1 {
		t.Errorf("new logo allowed for: %v", keys)
	}
	if keys, _ := st.ImageTitles(ctx, "logo", "/onlyeng123.png", 10); len(keys) != 0 {
		t.Errorf("old logo allowed for: %v", keys)
	}
	todo, _ := st.LogosToCheck(ctx, 10)
	if len(todo) != 1 || todo[0].Key() != "movie/tmdb/700" {
		t.Fatalf("left: %+v", todo)
	}

	// Without TMDB, nothing is asked and the title waits.
	source := logos.Source
	logos.Source = func(string) LogoSource { return nil }
	before := asked.Load()
	if done, err := logos.Once(ctx); err != nil || done || asked.Load() != before {
		t.Errorf("without TMDB: %v %v", done, err)
	}
	logos.Source = source
	failing.Store(false)
	// The title TMDB failed on is left an hour: not asked again before.
	before = asked.Load()
	if done, err := logos.Once(ctx); err != nil || done || asked.Load() != before {
		t.Errorf("within the hour: %v %v, %d requests", done, err, asked.Load()-before)
	}
	logos.now = func() time.Time { return time.Now().Add(failedFor + time.Minute) }
	if done, err := logos.Once(ctx); err != nil || !done {
		t.Fatalf("second pass: %v %v", done, err)
	}
	art, _ = st.Artwork(ctx, []string{"movie/tmdb/700"})
	if got := art["movie/tmdb/700"]["logo"]; got != "/failfixed1.png" {
		t.Errorf("after failing: %q", got)
	}
	// Nothing left: no request more.
	before = asked.Load()
	if done, err := logos.Once(ctx); err != nil || !done || asked.Load() != before {
		t.Errorf("empty list: %v %v, %d requests", done, err, asked.Load()-before)
	}
}
