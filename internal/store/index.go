package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ---- What reelid reads of TMDB, as Overfin keeps it --------------------------

// MatchTitle is a film or a series as identifying files weighs it, from
// what Overfin keeps of TMDB (its page fetched: details).
type MatchTitle struct {
	Name, OriginalName, Language string
	Year                         int
	Popularity                   float64
	Votes                        int
	IMDb                         string
	Runtime                      int // minutes
	// Names are its other names: alternative titles and translations.
	Names   []string
	Seasons []MatchSeasonCount
}

// MatchSeasonCount is a series' season and how many episodes TMDB lists.
type MatchSeasonCount struct{ Number, Episodes int }

// MatchTitleOf is the film ("movie") or series kept by TMDB ID, with its
// page; false when its page isn't kept.
func (s *Store) MatchTitleOf(ctx context.Context, kind, tmdb string) (MatchTitle, bool, error) {
	var t MatchTitle
	var year sql.NullInt64
	var popularity sql.NullFloat64
	var votes sql.NullInt64
	var imdb sql.NullString
	var details string
	err := s.read.QueryRowContext(ctx, `SELECT name, year, popularity, rating_votes, imdb, details FROM catalog_titles
		WHERE kind = ? AND tmdb = ? AND details IS NOT NULL`, kind, tmdb).Scan(&t.Name, &year, &popularity, &votes, &imdb, &details)
	if errors.Is(err, sql.ErrNoRows) {
		return MatchTitle{}, false, nil
	}
	if err != nil {
		return MatchTitle{}, false, err
	}
	t.Year, t.Popularity, t.Votes, t.IMDb = int(year.Int64), popularity.Float64, int(votes.Int64), imdb.String
	var d struct {
		OriginalName string   `json:"originalName"`
		Language     string   `json:"language"`
		Names        []string `json:"names"`
		Runtime      int      `json:"runtime"`
		Seasons      []struct {
			Number   int `json:"number"`
			Episodes int `json:"episodeCount"`
		} `json:"seasons"`
	}
	if err := json.Unmarshal([]byte(details), &d); err != nil {
		return MatchTitle{}, false, nil // unreadable: fetched again
	}
	t.OriginalName, t.Language, t.Names, t.Runtime = d.OriginalName, d.Language, d.Names, d.Runtime
	for _, se := range d.Seasons {
		t.Seasons = append(t.Seasons, MatchSeasonCount{se.Number, se.Episodes})
	}
	return t, true, nil
}

// MatchEpisode is an episode as identifying files weighs it: TMDB's ID,
// its number, length, names (the server's language, and English when
// kept) and air date.
type MatchEpisode struct {
	ID, Number, Runtime int
	Name, NameEn        string
	AirDate             string
}

// MatchSeasonOf is a series' season kept, in TMDB's own order; false when
// it isn't kept.
func (s *Store) MatchSeasonOf(ctx context.Context, series string, season int) ([]MatchEpisode, bool, error) {
	var one int
	err := s.read.QueryRowContext(ctx, `SELECT 1 FROM catalog_seasons WHERE series = ? AND season = ?`, series, season).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT coalesce(tmdb_id, 0), episode, coalesce(runtime, 0), name, coalesce(name_en, ''),
		coalesce(air_date, '') FROM catalog_episodes WHERE series = ? AND season = ? ORDER BY episode`, series, season)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []MatchEpisode
	for rows.Next() {
		var e MatchEpisode
		if err := rows.Scan(&e.ID, &e.Number, &e.Runtime, &e.Name, &e.NameEn, &e.AirDate); err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	return out, true, rows.Err()
}

// SetSeasonEnglishNames keeps a season's episodes' names in English, by
// TMDB's ID of each episode (for a server in another language, whose
// files are named in English); a specials season's, TMDB's own specials'
// too (own_specials), as TMDB's season 0 is theirs.
func (s *Store) SetSeasonEnglishNames(ctx context.Context, series string, season int, names map[int]string) error {
	done, ok := s.tmdbWrite(ctx)
	if !ok {
		return nil // TMDB's token was removed since this was fetched
	}
	defer done()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, name := range names {
		if _, err := tx.ExecContext(ctx, `UPDATE catalog_episodes SET name_en = ? WHERE series = ? AND season = ? AND tmdb_id = ?`,
			nullString(name), series, season, id); err != nil {
			return err
		}
		if season == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE own_specials SET name_en = ? WHERE series = ? AND tmdb_id = ?`,
				nullString(name), series, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ---- Overfin's files ---------------------------------------------------------

// IndexFile is one of the libraries' files as Overfin's index keeps it:
// where it is, what it is (its fingerprint), and the item and version it
// is in the index.
type IndexFile struct {
	Path, Library, Title string
	Size                 int64
	Modified             time.Time
	Fingerprint          string
	ItemID, SourceID     string
	AddedAt              time.Time
	// Subtitles are the subtitle files beside it, as their names say.
	Subtitles []IndexSubtitle
}

// IndexSubtitle is a subtitle file beside a video: its path, and what its
// name says of it.
type IndexSubtitle struct {
	Path            string `json:"path"`
	Language        string `json:"language,omitempty"`
	Forced          bool   `json:"forced,omitempty"`
	HearingImpaired bool   `json:"hearingImpaired,omitempty"`
	Default         bool   `json:"default,omitempty"`
}

func subtitlesJSON(subs []IndexSubtitle) any {
	if len(subs) == 0 {
		return nil
	}
	b, _ := json.Marshal(subs)
	return string(b)
}

func scanSubtitles(raw sql.NullString) []IndexSubtitle {
	if !raw.Valid {
		return nil
	}
	var subs []IndexSubtitle
	if json.Unmarshal([]byte(raw.String), &subs) != nil {
		return nil
	}
	return subs
}

// IndexFiles are every file of the index, or those of one library's
// title (library and title not ""), by path.
func (s *Store) IndexFiles(ctx context.Context, library, title string) (map[string]IndexFile, error) {
	q := `SELECT path, library_id, title, size, modified, coalesce(fingerprint, ''), item_id, source_id, added_at, subtitles FROM index_files`
	var args []any
	if library != "" {
		q += ` WHERE library_id = ? AND title = ?`
		args = append(args, library, title)
	}
	rows, err := s.read.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]IndexFile{}
	for rows.Next() {
		var f IndexFile
		var mod, added int64
		var subs sql.NullString
		if err := rows.Scan(&f.Path, &f.Library, &f.Title, &f.Size, &mod, &f.Fingerprint, &f.ItemID, &f.SourceID, &added, &subs); err != nil {
			return nil, err
		}
		f.Modified, f.AddedAt, f.Subtitles = time.Unix(mod, 0), time.Unix(added, 0), scanSubtitles(subs)
		out[f.Path] = f
	}
	return out, rows.Err()
}

// IndexTitles are the title folders the index has files of in a library.
func (s *Store) IndexTitles(ctx context.Context, library string) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT DISTINCT title FROM index_files WHERE library_id = ?`, library)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// setTitleFiles replaces the files of a library's title with files.
func (s *Store) setTitleFiles(ctx context.Context, tx *sql.Tx, library, title string, files []IndexFile) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM index_files WHERE library_id = ? AND title = ?`, library, title); err != nil {
		return err
	}
	for _, f := range files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO index_files (path, library_id, title, size, modified, fingerprint, item_id, source_id, added_at, subtitles)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (path) DO UPDATE SET library_id = excluded.library_id, title = excluded.title,
			size = excluded.size, modified = excluded.modified, fingerprint = excluded.fingerprint, item_id = excluded.item_id,
			source_id = excluded.source_id, added_at = excluded.added_at, subtitles = excluded.subtitles`,
			f.Path, library, title, f.Size, f.Modified.Unix(), nullString(f.Fingerprint), f.ItemID, f.SourceID, f.AddedAt.Unix(),
			subtitlesJSON(f.Subtitles)); err != nil {
			return err
		}
	}
	return nil
}

// IndexLibraries are the libraries the index has files of.
func (s *Store) IndexLibraries(ctx context.Context) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT DISTINCT library_id FROM index_files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ItemIndexFiles are an item's files, by path.
func (s *Store) ItemIndexFiles(ctx context.Context, itemID string) (map[string]IndexFile, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT path, library_id, title, size, modified, coalesce(fingerprint, ''), item_id,
		source_id, added_at, subtitles FROM index_files WHERE item_id = ?`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := map[string]IndexFile{}
	for rows.Next() {
		var f IndexFile
		var mod, added int64
		var subs sql.NullString
		if err := rows.Scan(&f.Path, &f.Library, &f.Title, &f.Size, &mod, &f.Fingerprint, &f.ItemID, &f.SourceID, &added, &subs); err != nil {
			return nil, err
		}
		f.Modified, f.AddedAt, f.Subtitles = time.Unix(mod, 0), time.Unix(added, 0), scanSubtitles(subs)
		files[f.Path] = f
	}
	return files, rows.Err()
}

// VersionFile is the path of an item's version (its file), and its
// library; false when the index has none.
func (s *Store) VersionFile(ctx context.Context, itemID, sourceID string) (string, bool, error) {
	var path string
	err := s.read.QueryRowContext(ctx, `SELECT path FROM index_files WHERE item_id = ? AND source_id = ? ORDER BY path LIMIT 1`,
		itemID, sourceID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return path, err == nil, err
}

// IndexedItem is an item as the index has it now: what a rebuild keeps
// (its place in its series, when it was added, its length, its dates).
type IndexedItem struct {
	ID, Kind, SeriesID, SeasonID string
	Season, Episode              int // -1 when none
	TMDB, Library                string
	AddedAt                      time.Time
	RuntimeMs                    int64
	PremiereDate                 string
	CommunityRating              *float64
}

func scanIndexed(rows *sql.Rows) (map[string]IndexedItem, error) {
	defer rows.Close()
	out := map[string]IndexedItem{}
	for rows.Next() {
		var it IndexedItem
		var series, season, tmdb, lib, premiere sql.NullString
		var sn, en, added, runtime sql.NullInt64
		var rating sql.NullFloat64
		if err := rows.Scan(&it.ID, &it.Kind, &series, &season, &sn, &en, &tmdb, &lib, &added, &runtime, &premiere, &rating); err != nil {
			return nil, err
		}
		it.SeriesID, it.SeasonID, it.TMDB, it.Library, it.PremiereDate = series.String, season.String, tmdb.String, lib.String, premiere.String
		it.Season, it.Episode = -1, -1
		if sn.Valid {
			it.Season = int(sn.Int64)
		}
		if en.Valid {
			it.Episode = int(en.Int64)
		}
		if added.Valid {
			it.AddedAt = time.Unix(added.Int64, 0)
		}
		it.RuntimeMs = runtime.Int64
		if rating.Valid {
			r := rating.Float64
			it.CommunityRating = &r
		}
		out[it.ID] = it
	}
	return out, rows.Err()
}

const indexedColumns = `id, kind, series_id, season_id, season_number, episode_number, tmdb, library_id, added_at, runtime_ms,
	premiere_date, community_rating`

// IndexedItems are the items of ids the index has, by ID.
func (s *Store) IndexedItems(ctx context.Context, ids []string) (map[string]IndexedItem, error) {
	if len(ids) == 0 {
		return map[string]IndexedItem{}, nil
	}
	b, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT `+indexedColumns+` FROM catalog_items WHERE id IN (SELECT value FROM json_each(?))`, string(b))
	if err != nil {
		return nil, err
	}
	return scanIndexed(rows)
}

// SeriesItems are a series' seasons and episodes the index has, by ID.
func (s *Store) SeriesItems(ctx context.Context, seriesID string) (map[string]IndexedItem, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT `+indexedColumns+` FROM catalog_items WHERE series_id = ?`, seriesID)
	if err != nil {
		return nil, err
	}
	return scanIndexed(rows)
}

// ---- Files that left, by fingerprint -----------------------------------------

// Departed is a file that left the index: its item and version, kept a
// while for it to be found again elsewhere (moved).
type Departed struct {
	Fingerprint      string
	ItemID, SourceID string
	AddedAt          time.Time
}

// departedFor is how long a file that left is waited for elsewhere.
const departedFor = 7 * 24 * time.Hour

// DepartedFiles are the files that left the index lately, by fingerprint.
func (s *Store) DepartedFiles(ctx context.Context) (map[string]Departed, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT fingerprint, item_id, source_id, added_at FROM index_departed WHERE left_at >= ?`,
		time.Now().Add(-departedFor).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Departed{}
	for rows.Next() {
		var d Departed
		var added int64
		if err := rows.Scan(&d.Fingerprint, &d.ItemID, &d.SourceID, &added); err != nil {
			return nil, err
		}
		d.AddedAt = time.Unix(added, 0)
		out[d.Fingerprint] = d
	}
	return out, rows.Err()
}

// setDeparted keeps files that left (left), forgets those found again
// (found, by fingerprint) and those waited for long enough.
func (s *Store) setDeparted(ctx context.Context, tx *sql.Tx, left []Departed, found []string, now time.Time) error {
	for _, fp := range found {
		if _, err := tx.ExecContext(ctx, `DELETE FROM index_departed WHERE fingerprint = ?`, fp); err != nil {
			return err
		}
	}
	for _, d := range left {
		if _, err := tx.ExecContext(ctx, `INSERT INTO index_departed (fingerprint, item_id, source_id, added_at, left_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (fingerprint) DO UPDATE SET item_id = excluded.item_id,
			source_id = excluded.source_id, added_at = excluded.added_at, left_at = excluded.left_at`,
			d.Fingerprint, d.ItemID, d.SourceID, d.AddedAt.Unix(), now.Unix()); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM index_departed WHERE left_at < ?`, now.Add(-departedFor).Unix()); err != nil {
		return err
	}
	return nil
}

// VersionFingerprints are the fingerprints the keepers took of versions'
// files (files.Cache), by item and version.
func (s *Store) VersionFingerprints(ctx context.Context, versions [][2]string) (map[[2]string]string, error) {
	out := map[[2]string]string{}
	for _, v := range versions {
		var fp string
		err := s.read.QueryRowContext(ctx, `SELECT fingerprint FROM preview_files WHERE item_id = ? AND source_id = ?`, v[0], v[1]).Scan(&fp)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[v] = fp
	}
	return out, nil
}

// HeldElsewhere are those of ids a file outside library's titles still
// holds: as its item, or as its item's series or season.
func (s *Store) HeldElsewhere(ctx context.Context, ids []string, library string, titles []string) (map[string]bool, error) {
	held := map[string]bool{}
	if len(ids) == 0 {
		return held, nil
	}
	rows, err := s.read.QueryContext(ctx, `SELECT x.value FROM json_each(?) x WHERE EXISTS (
			SELECT 1 FROM index_files f JOIN catalog_items c ON c.id = f.item_id
			WHERE (c.id = x.value OR c.series_id = x.value OR c.season_id = x.value)
				AND NOT (f.library_id = ? AND f.title IN (SELECT value FROM json_each(?))))`,
		jsonList(ids), library, jsonList(titles))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		held[id] = true
	}
	return held, rows.Err()
}

// ---- One change, written whole ----------------------------------------------

// IndexWrite is what indexing one change writes: its items (seen by the
// full pass Pass), its title folders' files, the files that left and
// those found again, reelid's matches, and the items no file holds any
// more.
type IndexWrite struct {
	Library string
	Items   []CatalogItem
	Pass    int64
	Titles  []TitleFiles
	Left    []Departed
	Found   []string
	Matches []ItemMatch
	Gone    []string
	At      time.Time
}

// TitleFiles are a title folder's files.
type TitleFiles struct {
	Title string
	Files []IndexFile
}

// WriteIndex writes a change in one transaction: one that fails leaves
// the index as it was, never half a move. The titles' keys are not
// refreshed (RefreshTitleKeys).
func (s *Store) WriteIndex(ctx context.Context, w IndexWrite) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		// The files first: their fingerprints find the hand fixes of the
		// items written (fixesOf).
		for _, t := range w.Titles {
			if err := s.setTitleFiles(ctx, tx, w.Library, t.Title, t.Files); err != nil {
				return err
			}
		}
		if len(w.Items) > 0 {
			if err := s.putCatalog(ctx, tx, w.Items, w.Pass); err != nil {
				return err
			}
		}
		if err := s.setDeparted(ctx, tx, w.Left, w.Found, w.At); err != nil {
			return err
		}
		for _, x := range w.Matches {
			if _, err := s.setMatch(ctx, tx, x, w.At); err != nil {
				return err
			}
		}
		if len(w.Gone) > 0 {
			return s.deleteCatalog(ctx, tx, w.Gone)
		}
		return nil
	})
}

// inTx runs f in a transaction, committed when f succeeds.
func (s *Store) inTx(ctx context.Context, f func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
