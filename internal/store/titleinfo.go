package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Titles, whether a library has them or not: what TMDB says about each,
// and the library's copies of it.

// TitleRef is a title key, parsed: movie/tmdb/949, series/tmdb/1399,
// series/tmdb/1399/s1, series/tmdb/1399/e63056 (an episode by TMDB's own
// ID), series/tmdb/1399/s1/e2 (one TMDB gives no ID; TMDB's, IMDb's or
// TVDB's IDs), or item/<id> for a file no one identified.
type TitleRef struct {
	Kind    string // movie, series, season, episode, item
	Source  string // tmdb, imdb, tvdb; "" for an item
	ID      string // the external ID, or the item's own
	Season  int    // seasons and episodes: where it is in the series' order
	Episode int    // episodes; an episode by ID has them once placed (Places)
	// EpisodeID is TMDB's ID of an episode; 0 for one known by its numbers.
	EpisodeID int
}

// ParseTitleKey checks a title key: a film's or a series' kind, its ID's
// source, the ID (1 to 20 letters and digits), then for a series a season
// ("s" and 1 to 4 digits) and an episode ("e" and 1 to 5 digits), or for a
// series on TMDB an episode by ID ("e" and 1 to 10 digits); or "item/" and
// 32 lowercase hexadecimal digits. Read by hand rather than by
// a regular expression: the valuation reads every key of every history,
// and the expression took a fifth of its time.
func ParseTitleKey(key string) (TitleRef, bool) {
	if id, ok := strings.CutPrefix(key, "item/"); ok {
		if len(id) != 32 || !allOf(id, isLowerHex) {
			return TitleRef{}, false
		}
		return TitleRef{Kind: "item", ID: id}, true
	}
	parts := strings.Split(key, "/")
	if len(parts) < 3 || len(parts) > 5 {
		return TitleRef{}, false
	}
	r := TitleRef{Kind: parts[0], Source: parts[1], ID: parts[2]}
	if r.Kind != "movie" && r.Kind != "series" {
		return TitleRef{}, false
	}
	if r.Source != "tmdb" && r.Source != "imdb" && r.Source != "tvdb" {
		return TitleRef{}, false
	}
	if len(r.ID) < 1 || len(r.ID) > 20 || !allOf(r.ID, isAlphanumeric) {
		return TitleRef{}, false
	}
	if len(parts) == 3 {
		return r, true
	}
	if r.Kind == "movie" {
		return TitleRef{}, false
	}
	var ok bool
	if len(parts) == 4 && r.Source == "tmdb" {
		if id, ok := keyNumber(parts[3], "e", 10); ok && id > 0 {
			r.Kind, r.EpisodeID = "episode", id
			return r, true
		}
	}
	if r.Season, ok = keyNumber(parts[3], "s", 4); !ok {
		return TitleRef{}, false
	}
	r.Kind = "season"
	if len(parts) == 5 {
		if r.Episode, ok = keyNumber(parts[4], "e", 5); !ok {
			return TitleRef{}, false
		}
		r.Kind = "episode"
	}
	return r, true
}

// keyNumber reads part as prefix then 1 to most digits.
func keyNumber(part, prefix string, most int) (int, bool) {
	digits, ok := strings.CutPrefix(part, prefix)
	if !ok || len(digits) < 1 || len(digits) > most || !allOf(digits, isDigit) {
		return 0, false
	}
	return atoi(digits), true
}

// allOf says whether every byte of s passes ok.
func allOf(s string, ok func(byte) bool) bool {
	for i := 0; i < len(s); i++ {
		if !ok(s[i]) {
			return false
		}
	}
	return true
}

func isDigit(c byte) bool        { return '0' <= c && c <= '9' }
func isLowerHex(c byte) bool     { return isDigit(c) || 'a' <= c && c <= 'f' }
func isAlphanumeric(c byte) bool { return isDigit(c) || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// Key is the ref's title key.
func (r TitleRef) Key() string {
	switch r.Kind {
	case "item":
		return "item/" + r.ID
	case "movie":
		return "movie/" + r.Source + "/" + r.ID
	case "series":
		return "series/" + r.Source + "/" + r.ID
	case "season":
		return "series/" + r.Source + "/" + r.ID + "/s" + strconv.Itoa(r.Season)
	}
	if r.EpisodeID > 0 {
		return "series/" + r.Source + "/" + r.ID + "/e" + strconv.Itoa(r.EpisodeID)
	}
	return "series/" + r.Source + "/" + r.ID + "/s" + strconv.Itoa(r.Season) + "/e" + strconv.Itoa(r.Episode)
}

// Series is the series a season or an episode is of.
func (r TitleRef) Series() TitleRef { return TitleRef{Kind: "series", Source: r.Source, ID: r.ID} }

// SeasonOf is the season an episode is in.
func (r TitleRef) SeasonOf() TitleRef {
	return TitleRef{Kind: "season", Source: r.Source, ID: r.ID, Season: r.Season}
}

// TMDB is the TMDB ID of the title, or of its series; "" without one.
func (r TitleRef) TMDB() string {
	if r.Source == "tmdb" {
		return r.ID
	}
	return ""
}

// TitleInfo is a title as Overfin shows it: what TMDB says about it, and
// which copies the library has.
type TitleInfo struct {
	Ref      TitleRef
	Name     string
	Year     int
	AirDate  string // seasons and episodes: YYYY-MM-DD, or ""
	Overview string
	Details  TitleDetails // films and series
	// Images are TMDB paths: a season or an episode has its series'
	// backdrop and logo.
	Poster, Backdrop, Logo, Still string
	// Frame is an episode's frame of its video (EpisodeFrames), by its
	// image ID, when TMDB has no still for it; "" otherwise.
	Frame string
	// Textless is a film's or a series' poster without text (TMDB's
	// without a language), "" when it has none: for tall screens.
	Textless string
	// SeriesName is a season's or an episode's series'; SeasonName, an
	// episode's season's ("" when TMDB doesn't name it).
	SeriesName, SeasonName string
	// Items are the library's copies, by item ID: for a series or a
	// season, its own items (to check access), not its episodes.
	Items []string
	// Peers are the paired servers holding it for us (ROADMAP.md
	// milestone 6), by ID: a film's or an episode's copies, a series' or a
	// season's own entry (its episodes count in Have).
	Peers []string
	// Have and Aired count a series' or a season's episodes (specials
	// aside, but a specials season's own): those the library has, and
	// those TMDB says have aired; Listed, all those TMDB lists.
	Have, Aired, Listed int
	// Known: TMDB's data for it is kept.
	Known bool
	// listed is what its series' page says of a season whose own page
	// isn't kept yet: its episode count (countEpisodes).
	listed int
	// ItemKind is what the index calls an unidentified file (movie,
	// episode…).
	ItemKind string
	// Certification is its rating in the ratings country (its series', for
	// a season or an episode): the most mature of its releases'; "" when it
	// has none there.
	Certification string
	// Age is its age as Overfin works it out from its ratings (TitleAge;
	// its series', for a season or an episode); nil when unknown.
	Age *int
	// Score is TMDB's users' rating of a film or a series, 0 to 10, from
	// Votes of them; 0 when it has none.
	Score float64
	Votes int
	// Untranslated: its texts aren't kept in the language asked for yet;
	// they're the default language's.
	Untranslated bool
	// Crew are who directed and wrote an episode (Character holds the
	// job); its guest stars are in Details.Cast.
	Crew []CastMember
}

// TitleInfos returns the titles of keys (those that parse), as of today
// (YYYY-MM-DD, for what has aired), their texts in language where they're
// kept ("" for the default language), as admins changed them where they
// did (the metadata editor).
func (s *Store) TitleInfos(ctx context.Context, keys []string, today, language string) (map[string]*TitleInfo, error) {
	out, err := s.titleInfos(ctx, keys, today, language, true)
	if err != nil {
		return nil, err
	}
	if err := s.applyEdits(ctx, out, language); err != nil {
		return nil, err
	}
	return out, nil
}

// TMDBTitleInfos is TitleInfos without admins' changes: as TMDB says, for
// the metadata editor to show beside them.
func (s *Store) TMDBTitleInfos(ctx context.Context, keys []string, today, language string) (map[string]*TitleInfo, error) {
	return s.titleInfos(ctx, keys, today, language, true)
}

// titleInfos is TitleInfos; batched, its films and series are read at once
// (infoBatch), else each on its own (as before; for tests to compare).
func (s *Store) titleInfos(ctx context.Context, keys []string, today, language string, batched bool) (map[string]*TitleInfo, error) {
	out := map[string]*TitleInfo{}
	country, err := s.RatingsCountry(ctx)
	if err != nil {
		return nil, err
	}
	if language != "" {
		if _, def, _, err := s.Languages(ctx); err != nil {
			return nil, err
		} else if language == def {
			language = ""
		}
	}
	// The films and series, read at once (infoBatch).
	var refs []TitleRef
	for _, k := range keys {
		if r, ok := ParseTitleKey(k); ok {
			refs = append(refs, r)
		}
	}
	var b *infoBatch
	if batched {
		if b, err = s.readBatch(ctx, refs, country); err != nil {
			return nil, err
		}
	}
	for _, k := range keys {
		if _, done := out[k]; done {
			continue
		}
		r, ok := ParseTitleKey(k)
		if !ok {
			continue
		}
		t, err := s.titleInfo(ctx, r, today, b)
		if err != nil {
			return nil, err
		}
		if tmdb := r.TMDB(); tmdb != "" {
			kind := "movie"
			if r.Kind != "movie" {
				kind = "series"
			}
			if key := keyOf(kind, tmdb); b.has(key) {
				t.Certification, t.Age = b.cert[key], b.age[key]
			} else {
				if t.Certification, err = s.certification(ctx, kind, tmdb, country); err != nil {
					return nil, err
				}
				if t.Age, err = s.titleAge(ctx, kind, tmdb); err != nil {
					return nil, err
				}
			}
		}
		if language != "" && t.Known {
			done, err := s.translate(ctx, t, language)
			if err != nil {
				return nil, err
			}
			t.Untranslated = !done
		}
		if language != "" {
			if err := s.translateLogo(ctx, t, language); err != nil {
				return nil, err
			}
		}
		out[k] = t
	}
	return out, nil
}

// TitleCopies are the copies the libraries have of titles, by key, as
// TitleInfos gives them (Items), for what needs nothing else of them:
// counting what a profile sees (visibility).
func (s *Store) TitleCopies(ctx context.Context, keys []string) (map[string][]string, error) {
	out := map[string][]string{}
	if keys = plainKeys(keys); len(keys) == 0 {
		return out, nil
	}
	rows, err := s.read.QueryContext(ctx, `SELECT i.title_key, i.id FROM catalog_items i
		JOIN (SELECT DISTINCT value FROM json_each(?)) j ON j.value = i.title_key ORDER BY i.title_key, i.id`, jsonList(keys))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, id string
		if err := rows.Scan(&key, &id); err != nil {
			return nil, err
		}
		out[key] = append(out[key], id)
	}
	return out, rows.Err()
}

func (s *Store) titleInfo(ctx context.Context, r TitleRef, today string, b *infoBatch) (*TitleInfo, error) {
	r, err := s.PlaceTitle(ctx, r)
	if err != nil {
		return nil, err
	}
	t := &TitleInfo{Ref: r}
	key := r.Key()
	if b.has(key) {
		t.Items = b.items[key]
	} else if t.Items, err = s.ids(ctx, `SELECT id FROM catalog_items WHERE title_key = ? ORDER BY id`, key); err != nil {
		return nil, err
	}
	if t.Peers, err = s.ids(ctx, `SELECT t.peer_id FROM peer_titles t JOIN peers p ON p.id = t.peer_id AND `+readPeer(false)+`
		WHERE t.title_key = ? ORDER BY p.paired_at, p.id`, key); err != nil {
		return nil, err
	}
	tmdb := r.TMDB()
	switch {
	case tmdb != "" && (r.Kind == "movie" || r.Kind == "series"):
		if err := s.fillTitle(ctx, t, r.Kind, tmdb, b); err != nil {
			return nil, err
		}
	case tmdb != "" && r.Kind == "season":
		var series TitleInfo
		if err := s.fillTitle(ctx, &series, "series", tmdb, b); err != nil {
			return nil, err
		}
		t.SeriesName, t.Backdrop, t.Logo = series.Name, series.Backdrop, series.Logo
		var poster sql.NullString
		err := s.read.QueryRowContext(ctx, `SELECT name, overview, coalesce(air_date, ''), poster FROM catalog_seasons
			WHERE series = ? AND season = ?`, tmdb, r.Season).Scan(&t.Name, &t.Overview, &t.AirDate, &poster)
		switch {
		case err == nil:
			t.Known, t.Poster = true, poster.String
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		default:
			// Its own page not fetched yet (nobody opened it): what its
			// series' page says, so it shows there and opening it fetches
			// the rest.
			for _, se := range series.Details.Seasons {
				if se.Number == r.Season {
					t.Name, t.AirDate, t.listed = se.Name, se.AirDate, se.EpisodeCount
				}
			}
		}
		if t.Poster == "" {
			t.Poster = series.Poster
		}
	case tmdb != "" && r.Kind == "episode":
		var series TitleInfo
		if err := s.fillTitle(ctx, &series, "series", tmdb, b); err != nil {
			return nil, err
		}
		t.SeriesName, t.Backdrop, t.Logo, t.Poster = series.Name, series.Backdrop, series.Logo, series.Poster
		if err := s.read.QueryRowContext(ctx, `SELECT name FROM catalog_seasons WHERE series = ? AND season = ?`,
			tmdb, r.Season).Scan(&t.SeasonName); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		var still, people sql.NullString
		var runtime sql.NullInt64
		err := s.read.QueryRowContext(ctx, `SELECT name, overview, coalesce(air_date, ''), runtime, still,
			coalesce(rating, 0), coalesce(votes, 0), people FROM catalog_episodes
			WHERE series = ? AND season = ? AND episode = ?`, tmdb, r.Season, r.Episode).
			Scan(&t.Name, &t.Overview, &t.AirDate, &runtime, &still, &t.Score, &t.Votes, &people)
		switch {
		case err == nil:
			t.Known, t.Still, t.Details.Runtime = true, still.String, int(runtime.Int64)
			if people.Valid {
				var p episodePeople
				if json.Unmarshal([]byte(people.String), &p) == nil {
					t.Details.Cast, t.Crew = p.Guests, p.Crew
				}
			}
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
	default:
		// Not on TMDB (yet): known by its file only, by the name and year
		// Overfin read from its names (identify.Title), with no picture.
		err := s.read.QueryRowContext(ctx, `SELECT name, coalesce(year, 0), kind FROM catalog_items WHERE title_key = ?
			ORDER BY id LIMIT 1`, key).Scan(&t.Name, &t.Year, &t.ItemKind)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if len(t.AirDate) >= 4 && t.Year == 0 {
		t.Year = atoi(t.AirDate[:4])
	}
	if r.Kind == "series" || r.Kind == "season" {
		if err := s.countEpisodes(ctx, t, today); err != nil {
			return nil, err
		}
	}
	if t.Still == "" && (r.Kind == "episode" || t.ItemKind == "episode") {
		if t.Frame, err = s.frameOf(ctx, key); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// fillTitle fills in a film's or a series' page and images: from the
// batch, when it read them.
func (s *Store) fillTitle(ctx context.Context, t *TitleInfo, kind, tmdb string, b *infoBatch) error {
	key := keyOf(kind, tmdb)
	var title *Title
	var err error
	if b.has(key) {
		title = b.titles[key]
	} else if title, err = s.TitleByTMDB(ctx, kind, tmdb); err != nil {
		return err
	}
	if title != nil {
		t.Name, t.Year, t.Overview, t.Poster, t.Backdrop = title.Name, title.Year, title.Overview, title.Poster, title.Backdrop
		t.Score, t.Votes = title.Rating, title.Votes
		if len(title.Details) > 0 {
			t.Known = true
			if err := s.details.decode(key, title.Details, &t.Details); err != nil {
				return err
			}
		}
	}
	// The keeper's images, picked in the panel's language, come first.
	var art map[string]map[string]string
	if b.has(key) {
		art = b.art
	} else if art, err = s.Artwork(ctx, []string{key}); err != nil {
		return err
	}
	if a := art[key]; a != nil {
		t.Poster, t.Backdrop, t.Logo, t.Textless = or(a["poster"], t.Poster), or(a["backdrop"], t.Backdrop), a["logo"], a["textless"]
	}
	return nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// countEpisodes counts a series' or a season's episodes, specials aside:
// those the library has, and those that aired by today (from TMDB's
// seasons when they're kept, else from its series page).
func (s *Store) countEpisodes(ctx context.Context, t *TitleInfo, today string) error {
	// A specials season counts its own; a series, the others'.
	specials := t.Ref.Kind == "season" && t.Ref.Season == 0
	var err error
	if t.Have, err = s.haveEpisodes(ctx, t.Ref, false); err != nil {
		return err
	}
	tmdb := t.Ref.TMDB()
	if tmdb == "" {
		return nil
	}
	q := `SELECT count(*), coalesce(sum(air_date IS NOT NULL AND air_date <= ?), 0) FROM catalog_episodes
		WHERE series = ? AND (season > 0 OR ?)`
	args := []any{today, tmdb, specials}
	if t.Ref.Kind == "season" {
		q += ` AND season = ?`
		args = append(args, t.Ref.Season)
	}
	if err := s.read.QueryRowContext(ctx, q, args...).Scan(&t.Listed, &t.Aired); err != nil {
		return err
	}
	if t.Listed == 0 && t.Ref.Kind == "season" && t.listed > 0 {
		// Not kept yet: its series page's count, aired once it has.
		t.Listed = t.listed
		if t.AirDate != "" && t.AirDate <= today {
			t.Aired = t.listed
		}
	}
	if t.Listed == 0 && t.Ref.Kind == "series" {
		// No season kept yet: the series page's counts.
		for _, se := range t.Details.Seasons {
			if se.Number > 0 {
				t.Aired += se.EpisodeCount
			}
		}
	}
	return nil
}

// haveEpisodes counts a series' or a season's episodes that the library
// has and paired servers hold for us (with trustedOnly, only trusted ones:
// readPeer), specials aside but in a specials season: a peer's by the
// season its key names (one named by its TMDB ID alone counts for its
// series only).
func (s *Store) haveEpisodes(ctx context.Context, ref TitleRef, trustedOnly bool) (int, error) {
	specials := ref.Kind == "season" && ref.Season == 0
	lo, hi := keyRange(ref.Series().Key() + "/")
	season := -1
	if ref.Kind == "season" {
		season = ref.Season
	}
	peerSeason := `CASE WHEN t.title_key GLOB '*/s[0-9]*/e[0-9]*' THEN CAST(substr(t.title_key, length(?) + 3) AS INTEGER) END`
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(DISTINCT k) FROM (
			SELECT title_key AS k FROM catalog_items
			WHERE kind = 'episode' AND title_key >= ? AND title_key < ? AND (coalesce(shown_season, season_number, 0) > 0 OR ?)
				AND (? < 0 OR coalesce(shown_season, season_number) = ?)
			UNION ALL SELECT t.title_key FROM peer_titles t JOIN peers p ON p.id = t.peer_id AND `+readPeer(trustedOnly)+`
			WHERE t.kind = 'episode' AND t.title_key >= ? AND t.title_key < ?
				AND (coalesce(`+peerSeason+`, 1) > 0 OR ?) AND (? < 0 OR `+peerSeason+` = ?))`,
		lo, hi, specials, season, season,
		lo, hi, ref.Series().Key(), specials, season, ref.Series().Key(), season).Scan(&n)
	return n, err
}

// TrustedEpisodes counts a series' or a season's episodes as countEpisodes
// does (Have), paired servers' only from trusted ones: what a profile with
// an age limit has of it (Access.TrustedOnly). It returns the counts by
// the titles' keys; other kinds are left out.
func (s *Store) TrustedEpisodes(ctx context.Context, refs []TitleRef) (map[string]int, error) {
	out := map[string]int{}
	for _, ref := range refs {
		if ref.Kind != "series" && ref.Kind != "season" {
			continue
		}
		n, err := s.haveEpisodes(ctx, ref, true)
		if err != nil {
			return nil, err
		}
		out[ref.Key()] = n
	}
	return out, nil
}

// SeasonCopies are the library's copies of the episodes of seasons, as
// they're shown (a chosen order's season), specials only in a specials
// season, by the seasons' keys: what a season no item of its own has (one
// only a chosen order makes) is judged by (visibility). Other kinds are
// left out.
func (s *Store) SeasonCopies(ctx context.Context, refs []TitleRef) (map[string][]string, error) {
	out := map[string][]string{}
	for _, ref := range refs {
		if ref.Kind != "season" {
			continue
		}
		lo, hi := keyRange(ref.Series().Key() + "/")
		ids, err := s.ids(ctx, `SELECT id FROM catalog_items WHERE kind = 'episode' AND title_key >= ? AND title_key < ?
			AND coalesce(shown_season, season_number, 0) = ? ORDER BY id`, lo, hi, ref.Season)
		if err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			out[ref.Key()] = ids
		}
	}
	return out, nil
}

// AllowedEpisodes counts a series' or a season's episodes as countEpisodes
// does (specials aside but in a specials season), only those of the
// libraries the access allows, and none a paired server holds: what a
// profile limited to some libraries or categories has of it (SECURITY.md
// rules 42 and 43). It returns the counts by the titles' keys; other kinds
// are left out.
func (s *Store) AllowedEpisodes(ctx context.Context, a Access, refs []TitleRef) (map[string]int, error) {
	cond, condArgs := a.itemAllowed("i")
	out := map[string]int{}
	for _, ref := range refs {
		if ref.Kind != "series" && ref.Kind != "season" {
			continue
		}
		specials := ref.Kind == "season" && ref.Season == 0
		season := -1
		if ref.Kind == "season" {
			season = ref.Season
		}
		lo, hi := keyRange(ref.Series().Key() + "/")
		args := append([]any{lo, hi, specials, season, season}, condArgs...)
		var n int
		if err := s.read.QueryRowContext(ctx, `SELECT count(DISTINCT i.title_key) FROM catalog_items i
			WHERE i.kind = 'episode' AND i.title_key >= ? AND i.title_key < ? AND (coalesce(i.shown_season, i.season_number, 0) > 0 OR ?)
				AND (? < 0 OR coalesce(i.shown_season, i.season_number) = ?) AND `+cond, args...).Scan(&n); err != nil {
			return nil, err
		}
		out[ref.Key()] = n
	}
	return out, nil
}

// SeasonEpisodes lists the episodes of a series' season as titles: those
// TMDB lists, those the library has, and those paired servers hold for
// us (with trustedOnly, only trusted ones: readPeer), by number.
func (s *Store) SeasonEpisodes(ctx context.Context, season TitleRef, trustedOnly bool) ([]int, error) {
	seen := map[int]bool{}
	var out []int
	add := func(q string, args ...any) error {
		rows, err := s.read.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n int
			if err := rows.Scan(&n); err != nil {
				return err
			}
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
		return rows.Err()
	}
	if tmdb := season.TMDB(); tmdb != "" {
		if err := add(`SELECT episode FROM catalog_episodes WHERE series = ? AND season = ? ORDER BY episode`, tmdb, season.Season); err != nil {
			return nil, err
		}
	}
	lo, hi := keyRange(season.Series().Key() + "/")
	if err := add(`SELECT DISTINCT coalesce(shown_episode, episode_number) FROM catalog_items WHERE kind = 'episode' AND title_key >= ? AND title_key < ?
		AND coalesce(shown_season, season_number) = ? AND episode_number IS NOT NULL ORDER BY 1`, lo, hi, season.Season); err != nil {
		return nil, err
	}
	// Those paired servers hold for us, by the numbers their keys name.
	plo, phi := keyRange(season.Key() + "/e")
	if err := add(`SELECT CAST(substr(t.title_key, ?) AS INTEGER) FROM peer_titles t JOIN peers p ON p.id = t.peer_id AND `+readPeer(trustedOnly)+`
		WHERE t.kind = 'episode' AND t.title_key >= ? AND t.title_key < ? AND t.title_key GLOB '*/e[0-9]*'`, len(plo)+1, plo, phi); err != nil {
		return nil, err
	}
	slices.Sort(out)
	return out, nil
}

// SeriesSeasons lists a series' seasons by number: those TMDB lists, those
// the library has, and those paired servers hold for us (with
// trustedOnly, only trusted ones: readPeer).
func (s *Store) SeriesSeasons(ctx context.Context, series TitleRef, listed []SeasonInfo, trustedOnly bool) ([]int, error) {
	seen := map[int]bool{}
	var out []int
	for _, se := range listed {
		if !seen[se.Number] {
			seen[se.Number] = true
			out = append(out, se.Number)
		}
	}
	lo, hi := keyRange(series.Key() + "/")
	rows, err := s.read.QueryContext(ctx, `SELECT DISTINCT coalesce(shown_season, season_number) FROM catalog_items
		WHERE (kind = 'episode' OR (kind = 'season' AND NOT EXISTS (SELECT 1 FROM series_orders o WHERE o.series = ?)))
		AND title_key >= ? AND title_key < ? AND season_number IS NOT NULL
		UNION SELECT CAST(substr(t.title_key, ?) AS INTEGER) FROM peer_titles t JOIN peers p ON p.id = t.peer_id AND `+readPeer(trustedOnly)+`
		WHERE t.kind IN ('season', 'episode') AND t.title_key >= ? AND t.title_key < ? AND t.title_key GLOB '*/s[0-9]*'`,
		series.ID, lo, hi, len(lo)+2, lo, hi)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, rows.Err()
}

// Held says whether a library here, or a paired server's we read, has the
// title: then the artwork keeper keeps its images, seasons included.
func (s *Store) Held(ctx context.Context, kind, tmdb string) (bool, error) {
	var ok bool
	err := s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_items WHERE kind = ? AND tmdb = ?)
		OR EXISTS (SELECT 1 FROM peer_titles WHERE title_key = ? || '/tmdb/' || ?)`, kind, tmdb, kind, tmdb).Scan(&ok)
	return ok, err
}

// InLibrary says whether a library has a film or a series (by TMDB ID).
func (s *Store) InLibrary(ctx context.Context, kind, tmdb string) (bool, error) {
	var ok bool
	err := s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_items WHERE kind = ? AND tmdb = ?)`, kind, tmdb).Scan(&ok)
	return ok, err
}

// ImageTitles lists the titles (by key) an image of TMDB's, at path, is
// one of: a title's poster, backdrop or logo (TMDB's, or one an admin
// chose), a season's poster, an episode's still, a cast member's photo.
// At most limit.
func (s *Store) ImageTitles(ctx context.Context, typ, path string, limit int) ([]string, error) {
	var q string
	switch typ {
	case "poster":
		// Each column asked on its own, so its index serves (migration 086).
		q = `SELECT key FROM artwork WHERE (type = ?1 OR type = 'textless') AND path = ?2
			UNION SELECT kind || '/tmdb/' || tmdb FROM catalog_titles WHERE poster = ?2
			UNION SELECT 'series/tmdb/' || series || '/s' || season FROM catalog_seasons WHERE poster = ?2
			UNION SELECT kind || '/tmdb/' || tmdb FROM title_edits WHERE field = ?1 AND value = ?2`
	case "backdrop":
		q = `SELECT key FROM artwork WHERE type = ?1 AND path = ?2
			UNION SELECT kind || '/tmdb/' || tmdb FROM catalog_titles WHERE backdrop = ?2
			UNION SELECT kind || '/tmdb/' || tmdb FROM title_edits WHERE field = ?1 AND value = ?2`
	case "logo":
		q = `SELECT key FROM artwork WHERE type = ?1 AND path = ?2
			UNION SELECT kind || '/tmdb/' || tmdb FROM catalog_title_texts WHERE logo = ?2 AND logo != ''
			UNION SELECT kind || '/tmdb/' || tmdb FROM title_edits WHERE field = ?1 AND value = ?2`
	case "profile":
		// A film's or a series' cast member.
		q = `SELECT key FROM cast_photos WHERE ?1 = 'profile' AND path = ?2`
	case "still":
		q = `SELECT key FROM artwork WHERE type = ?1 AND path = ?2
			UNION SELECT 'series/tmdb/' || series || '/s' || season || '/e' || episode FROM catalog_episodes WHERE still = ?2`
	default:
		return nil, nil
	}
	return s.ids(ctx, `SELECT key FROM (`+q+`) LIMIT ?3`, typ, path, limit)
}

// ContinueTitles lists, by title key, what a profile is in the middle of
// and the next episode of each series it follows, together, the last
// watched first: Continue Watching, in titles. The next episode is the
// first after the last one watched that it hasn't watched, among those
// TMDB lists as aired by today and those a library has, so one no library
// has comes next too. A series shows once: an episode in the middle stands
// for it. Specials (season 0) come next only after a special. At most
// limit.
func (s *Store) ContinueTitles(ctx context.Context, profileID, today string, limit int) ([]string, error) {
	type entry struct {
		key string
		at  int64
	}
	var out []entry
	inProgress := map[string]bool{} // series keys
	dismissed, err := s.dismissed(ctx, profileID)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT title, coalesce(last_played_at, 0) FROM profile_titles
		WHERE profile_id = ? AND position_ms > 0 ORDER BY last_played_at DESC LIMIT 500`, profileID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.key, &e.at); err != nil {
			rows.Close()
			return nil, err
		}
		if r, ok := ParseTitleKey(e.key); ok && r.Kind == "episode" {
			// One line a series: its latest in the middle (newest first);
			// none when taken out of Continue Watching since.
			sk := r.Series().Key()
			if inProgress[sk] || (dismissed[sk] > 0 && dismissed[sk] >= e.at) {
				continue
			}
			inProgress[sk] = true
		}
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Each followed series' last watched episode.
	type last struct {
		ref, id TitleRef // its place, and as watched (by ID, for PlaceWatched)
		at      int64
	}
	lasts := map[string]last{}
	var order []string
	rows, err = s.read.QueryContext(ctx, `SELECT title, coalesce(last_played_at, 0) FROM profile_titles
		WHERE profile_id = ? AND played = 1 AND title LIKE 'series/%/e%' ORDER BY last_played_at DESC`, profileID)
	if err != nil {
		return nil, err
	}
	type played struct {
		ref TitleRef
		at  int64
	}
	var watched []played
	for rows.Next() {
		var key string
		var at int64
		if err := rows.Scan(&key, &at); err != nil {
			rows.Close()
			return nil, err
		}
		if r, ok := ParseTitleKey(key); ok && r.Kind == "episode" {
			watched = append(watched, played{r, at})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	places := Places{}
	for _, w := range watched {
		if err := s.addPlaces(ctx, places, w.ref); err != nil {
			return nil, err
		}
		r, ok := places.Of(w.ref)
		if !ok {
			// Left out of the order, with no season to go in: at its
			// file's numbers (PlaceWatched).
			if r, err = s.PlaceWatched(ctx, profileID, w.ref); err != nil {
				return nil, err
			}
			if r.Season == 0 && r.Episode == 0 {
				continue
			}
		}
		at := w.at
		sk := r.Series().Key()
		l, seen := lasts[sk]
		if !seen {
			order = append(order, sk)
		}
		if !seen || at > l.at || (at == l.at && (r.Season > l.ref.Season || (r.Season == l.ref.Season && r.Episode > l.ref.Episode))) {
			lasts[sk] = last{r, w.ref, at}
		}
	}
	// The series come latest first: once limit next episodes are found,
	// any after them comes later in the list, past the page.
	nexts := 0
	for i, sk := range order {
		if i == 200 || nexts == limit {
			break
		}
		l := lasts[sk]
		// Taken out of Continue Watching since it was last watched.
		if inProgress[sk] || (dismissed[sk] > 0 && dismissed[sk] >= l.at) {
			continue
		}
		// Of an episode listed twice, after the listing it watched.
		if l.id.EpisodeID > 0 {
			if l.ref, err = s.PlaceWatched(ctx, profileID, l.id); err != nil {
				return nil, err
			}
		}
		next, err := s.nextEpisode(ctx, profileID, l.ref, today)
		if err != nil {
			return nil, err
		}
		if next != "" {
			out = append(out, entry{next, l.at})
			nexts++
		}
	}
	slices.SortStableFunc(out, func(a, b entry) int { return cmp.Compare(b.at, a.at) })
	keys := make([]string, 0, min(len(out), limit))
	for _, e := range out {
		if len(keys) == limit {
			break
		}
		keys = append(keys, e.key)
	}
	return keys, nil
}

// NextEpisodeAfter is the key of the episode after key (an episode's) that
// the profile hasn't watched, as Continue Watching picks it, after the
// listing it watched of one listed twice (PlaceWatched); "" when there's
// none: what follows one the profile may not see.
func (s *Store) NextEpisodeAfter(ctx context.Context, profileID, key, today string) (string, error) {
	r, ok := ParseTitleKey(key)
	if !ok || r.Kind != "episode" {
		return "", nil
	}
	r, err := s.PlaceWatched(ctx, profileID, r)
	if err != nil || (r.EpisodeID > 0 && r.Season == 0 && r.Episode == 0) {
		return "", err
	}
	return s.nextEpisode(ctx, profileID, r, today)
}

// nextEpisode is the key of the episode after w that the profile hasn't
// watched, or "" when there's none.
func (s *Store) nextEpisode(ctx context.Context, profileID string, w TitleRef, today string) (string, error) {
	series := w.Series().Key()
	// TMDB's aired episodes and the library's, as (season, episode).
	q := `SELECT season, episode FROM (
			SELECT season, episode FROM catalog_episodes WHERE series = ? AND ? = 'tmdb' AND air_date IS NOT NULL AND air_date <= ?
			UNION SELECT coalesce(shown_season, season_number), coalesce(shown_episode, episode_number) FROM catalog_items WHERE kind = 'episode'
				AND title_key >= ? AND title_key < ? AND season_number IS NOT NULL AND episode_number IS NOT NULL) o
		WHERE (season > ? OR (season = ? AND episode > ?)) AND (season > 0 OR ? = 0)
			AND NOT EXISTS (SELECT 1 FROM profile_titles x WHERE x.profile_id = ? AND x.played = 1
				AND x.title IN (? || '/s' || o.season || '/e' || o.episode, ? || '/e' || (SELECT e.tmdb_id FROM catalog_episodes e
					WHERE e.series = ? AND e.season = o.season AND e.episode = o.episode)))
		ORDER BY season, episode LIMIT 1`
	var sn, en int
	lo, hi := keyRange(series + "/")
	err := s.read.QueryRowContext(ctx, q, w.ID, w.Source, today, lo, hi,
		w.Season, w.Season, w.Episode, w.Season, profileID, series, series, w.ID).Scan(&sn, &en)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return TitleRef{Kind: "episode", Source: w.Source, ID: w.ID, Season: sn, Episode: en}.Key(), nil
}

// certification is a title's rating in a country, the most mature of its
// releases' there (by the country's scale); "" when it has none.
func (s *Store) certification(ctx context.Context, kind, tmdb, country string) (string, error) {
	var c string
	err := s.read.QueryRowContext(ctx, `SELECT r.certification FROM title_ratings r
		LEFT JOIN rating_scales sc ON sc.kind = r.kind AND sc.country = r.country AND sc.certification = r.certification
		WHERE r.kind = ? AND r.tmdb = ? AND r.country = ?
		ORDER BY coalesce(sc.position, -1) DESC, r.certification LIMIT 1`, kind, tmdb, country).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return c, err
}

// titleAge is a film's or a series' age (title_ages), nil when unknown.
func (s *Store) titleAge(ctx context.Context, kind, tmdb string) (*int, error) {
	var age int
	err := s.read.QueryRowContext(ctx, `SELECT age FROM title_ages WHERE kind = ? AND tmdb = ?`, kind, tmdb).Scan(&age)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &age, nil
}

// ListTitleKeys lists the titles in TMDB's lists Overfin keeps (trending,
// popular, upcoming), by key, whether a library has them or not.
func (s *Store) ListTitleKeys(ctx context.Context) ([]string, error) {
	return s.ids(ctx, `SELECT DISTINCT kind || '/tmdb/' || tmdb FROM catalog_lists`)
}

// LibraryTitleKeys lists the titles the libraries have, by key: films,
// series, and the seasons and episodes they have of each. Files no one
// identified aren't in it.
func (s *Store) LibraryTitleKeys(ctx context.Context) ([]string, error) {
	keys, err := s.ids(ctx, `SELECT DISTINCT title_key FROM catalog_items
		WHERE title_key IS NOT NULL AND title_key NOT LIKE 'item/%'`)
	if err != nil {
		return nil, err
	}
	// The seasons of the episodes, by the files' numbers: an episode's key by
	// ID doesn't say them.
	rows, err := s.read.QueryContext(ctx, `SELECT DISTINCT title_key, coalesce(shown_season, season_number) FROM catalog_items
		WHERE kind = 'episode' AND title_key IS NOT NULL AND title_key NOT LIKE 'item/%' AND season_number IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seasons := map[string]bool{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		if r, ok := ParseTitleKey(k); ok && r.Kind == "episode" {
			r.Season = n
			seasons[r.SeasonOf().Key()] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for k := range seasons {
		keys = append(keys, k)
	}
	return keys, nil
}
