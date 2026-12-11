package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ---- Catalog --------------------------------------------------------------------

// CatalogItem is one title of the library, as the catalog indexes it.
type CatalogItem struct {
	ID   string
	Kind string // movie, series, season, episode
	// Name and Year are what Overfin reads from its folder's and file's
	// names (identify.Title), shown while TMDB doesn't know it; SortName,
	// what Name sorts as.
	Name          string
	SortName      string
	Year          int // 0 when unknown
	SeriesID      string
	SeasonID      string
	SeasonNumber  *int
	EpisodeNumber *int
	TMDB          string
	IMDb          string
	TVDB          string
	Rating        string
	// For listings: the library it's in (empty: unchanged), when it was
	// added, its release date (YYYY-MM-DD) and its rating score.
	LibraryID       string
	AddedAt         time.Time
	PremiereDate    string
	CommunityRating *float64
	// FolderName and FileName are the last names of where it is (a film's
	// folder and file, a series' folder); RuntimeMs, a film's length.
	FolderName, FileName string
	RuntimeMs            int64
	// AudioLanguages are a film's or an episode's audio languages, two
	// letters each.
	AudioLanguages []string
	// AudioTags and SubtitleTags are its languages as the player lists
	// them: main audio tracks (with a region when known, "fr-CA") and
	// subtitles, forced ones aside.
	AudioTags, SubtitleTags []string
	// EpisodeNumberEnd is the last episode a file holding several holds
	// (S01E01-E02: 2); nil for one.
	EpisodeNumberEnd *int
}

// copiesRead says, in PutCatalog's upsert, that the item has a copy read
// from its file (catalog_copies): its languages and its picture are its
// copies' (only copies give them).
const copiesRead = `EXISTS (SELECT 1 FROM catalog_copies c WHERE c.item_id = catalog_items.id AND c.minimal = 0 AND c.languages IS NOT NULL)`

// rangeID is the index row of an episode n held by item, after its first:
// derived from the item's ID, so it stays the same pass after pass.
func rangeID(item string, n int) string {
	sum := sha256.Sum256([]byte(item + ":" + strconv.Itoa(n)))
	return hex.EncodeToString(sum[:16])
}

// maxRange bounds how many episodes one file may hold.
const maxRange = 20

// PutCatalog adds or updates titles, marking them seen by the full pass
// pass (the current one, for changes read between passes).
func (s *Store) PutCatalog(ctx context.Context, items []CatalogItem, pass int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return s.putCatalog(ctx, tx, items, pass) })
}

// putCatalog is PutCatalog within tx.
// searchOwn is a film's or series' own name as searches read it (folded
// as queries are, migration 172); none for other items.
func searchOwn(it CatalogItem) any {
	if it.Kind != "movie" && it.Kind != "series" {
		return nil
	}
	return Fold(it.Name)
}

func (s *Store) putCatalog(ctx context.Context, tx *sql.Tx, items []CatalogItem, pass int64) error {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO catalog_items (id, kind, name, sort_name, year,
		series_id, season_id, season_number, episode_number, tmdb, imdb, tvdb, rating,
		seen, library_id, added_at, premiere_date, community_rating,
		folder_name, file_name, runtime_ms, matched_tmdb, audio_languages, audio_tags, subtitle_tags, picture, search_own)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)
		ON CONFLICT (id) DO UPDATE SET kind = excluded.kind, name = excluded.name, search_own = excluded.search_own,
			sort_name = excluded.sort_name, year = excluded.year, series_id = excluded.series_id,
			season_id = excluded.season_id, season_number = excluded.season_number,
			episode_number = excluded.episode_number, tmdb = excluded.tmdb, imdb = excluded.imdb,
			tvdb = excluded.tvdb, rating = excluded.rating, seen = excluded.seen,
			library_id = coalesce(excluded.library_id, library_id), added_at = excluded.added_at,
			premiere_date = excluded.premiere_date, community_rating = excluded.community_rating,
			folder_name = excluded.folder_name, file_name = excluded.file_name, runtime_ms = excluded.runtime_ms,
			matched_tmdb = excluded.matched_tmdb,
			audio_languages = CASE WHEN `+copiesRead+` THEN audio_languages ELSE excluded.audio_languages END,
			audio_tags = CASE WHEN `+copiesRead+` THEN audio_tags ELSE excluded.audio_tags END,
			subtitle_tags = CASE WHEN `+copiesRead+` THEN subtitle_tags ELSE excluded.subtitle_tags END,
			picture = CASE WHEN `+copiesRead+` THEN picture ELSE NULL END`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	// A series' episodes of this write, not in the catalog yet: their files
	// may carry its hand fix (foundTMDB).
	members := map[string][]string{}
	for _, it := range items {
		if it.Kind == "episode" && it.SeriesID != "" {
			members[it.SeriesID] = append(members[it.SeriesID], it.ID)
		}
	}
	for _, it := range items {
		var added any
		if !it.AddedAt.IsZero() {
			added = it.AddedAt.Unix()
		}
		// A film or a season the index didn't have arrived (title_history).
		arrived := false
		if it.Kind == "movie" || it.Kind == "season" {
			var one int
			arrived = errors.Is(tx.QueryRowContext(ctx, `SELECT 1 FROM catalog_items WHERE id = ?`, it.ID).Scan(&one), sql.ErrNoRows)
		}
		tmdb := s.foundTMDB(ctx, tx, it, members[it.ID])
		// A film's new copy, or its file replaced (an upgrade: a new item),
		// while another copy of it is here: it didn't arrive.
		if arrived && it.Kind == "movie" && tmdb != "" {
			var other int
			if tx.QueryRowContext(ctx, `SELECT 1 FROM catalog_items WHERE kind = 'movie' AND tmdb = ? AND id <> ? LIMIT 1`, tmdb, it.ID).Scan(&other) == nil {
				arrived = false
			}
		}
		// A season while the same one is in another of the series' items
		// (its folder moved to another of the show's folders, merged, or
		// split out): it didn't arrive, as deleteCatalog doesn't record it
		// as left.
		if arrived && it.Kind == "season" && it.SeasonNumber != nil && it.SeriesID != "" {
			var other int
			if tx.QueryRowContext(ctx, `SELECT 1 FROM catalog_items c JOIN catalog_items s ON s.id = c.series_id
				WHERE c.kind = 'season' AND c.season_number = ? AND c.id <> ?
					AND s.tmdb = (SELECT tmdb FROM catalog_items WHERE id = ?) LIMIT 1`, *it.SeasonNumber, it.ID, it.SeriesID).Scan(&other) == nil {
				arrived = false
			}
		}
		if _, err := stmt.ExecContext(ctx, it.ID, it.Kind, it.Name, it.SortName, nullInt(it.Year),
			nullString(it.SeriesID), nullString(it.SeasonID), it.SeasonNumber, it.EpisodeNumber,
			nullString(tmdb), nullString(it.IMDb), nullString(it.TVDB), it.Rating,
			pass,
			nullString(it.LibraryID), added, nullString(it.PremiereDate), it.CommunityRating,
			nullString(it.FolderName), nullString(it.FileName), nullInt64(it.RuntimeMs), nullString(it.TMDB),
			jsonList(it.AudioLanguages), jsonList(it.AudioTags), jsonList(it.SubtitleTags), searchOwn(it)); err != nil {
			return err
		}
		if arrived {
			at := time.Now()
			if !it.AddedAt.IsZero() {
				at = it.AddedAt
			}
			if err := recordHistory(ctx, tx, "arrived", it.Kind, it.ID, it.SeriesID, it.SeasonNumber, tmdb, it.TVDB, at); err != nil {
				return err
			}
		}
		// A file of several episodes: a row for each one after its first,
		// as the item is, pointing to it. Kept from one pass to the next
		// (their title key too, which RefreshTitleKeys sets): deleted and
		// made again, each would be told to paired servers as changed, and
		// go missing from listings until the keys are set again. An item no
		// longer an episode (its file indexed as a film) keeps none.
		first, last := 0, -1
		if it.Kind == "episode" && it.EpisodeNumber != nil && it.EpisodeNumberEnd != nil {
			first, last = *it.EpisodeNumber+1, min(*it.EpisodeNumberEnd, *it.EpisodeNumber+maxRange)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_items WHERE range_of = ? AND NOT (episode_number BETWEEN ? AND ?)`,
			it.ID, first, last); err != nil {
			return err
		}
		for n := first; n <= last; n++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_items (id, kind, name, sort_name, year,
						series_id, season_id, season_number, episode_number, tmdb, imdb, tvdb, rating,
						seen, library_id, added_at, premiere_date, community_rating,
						folder_name, file_name, runtime_ms, matched_tmdb, audio_languages, audio_tags, subtitle_tags, picture, range_of)
					SELECT ?, kind, name, sort_name, year, series_id, season_id, season_number, ?, tmdb, imdb, tvdb, rating,
						seen, library_id, added_at, premiere_date, community_rating,
						folder_name, file_name, runtime_ms, matched_tmdb, audio_languages, audio_tags, subtitle_tags, picture, id
					FROM catalog_items WHERE id = ? AND true
					ON CONFLICT (id) DO UPDATE SET kind = excluded.kind, name = excluded.name, sort_name = excluded.sort_name,
						year = excluded.year, series_id = excluded.series_id, season_id = excluded.season_id,
						season_number = excluded.season_number, episode_number = excluded.episode_number, tmdb = excluded.tmdb,
						imdb = excluded.imdb, tvdb = excluded.tvdb, rating = excluded.rating, seen = excluded.seen,
						library_id = excluded.library_id, added_at = excluded.added_at, premiere_date = excluded.premiere_date,
						community_rating = excluded.community_rating, folder_name = excluded.folder_name,
						file_name = excluded.file_name, runtime_ms = excluded.runtime_ms, matched_tmdb = excluded.matched_tmdb,
						audio_languages = excluded.audio_languages, audio_tags = excluded.audio_tags,
						subtitle_tags = excluded.subtitle_tags, picture = excluded.picture,
						range_of = excluded.range_of`,
				rangeID(it.ID, n), n, it.ID); err != nil {
				return err
			}
		}
	}
	// A season that arrived before its series was indexed gets its IDs once
	// the series is: kept with it, should both leave later.
	if _, err := tx.ExecContext(ctx, `UPDATE title_history SET
			tmdb = coalesce(tmdb, (SELECT s.tmdb FROM catalog_items s WHERE s.id = title_history.series_id)),
			tvdb = coalesce(tvdb, (SELECT s.tvdb FROM catalog_items s WHERE s.id = title_history.series_id))
		WHERE kind = 'season' AND (tmdb IS NULL OR tvdb IS NULL)
			AND series_id IN (SELECT id FROM catalog_items WHERE kind = 'series')`); err != nil {
		return err
	}
	return nil
}

// UnseenCatalog lists the titles the full pass pass didn't see: gone from
// the library, or missed, which the caller checks before deleting them.
func (s *Store) UnseenCatalog(ctx context.Context, pass int64) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id FROM catalog_items WHERE seen < ?`, pass)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DeleteCatalog removes titles from the index: the films and seasons
// among them left the libraries (title_history).
func (s *Store) DeleteCatalog(ctx context.Context, ids []string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return s.deleteCatalog(ctx, tx, ids) })
}

// deleteCatalog is DeleteCatalog within tx.
func (s *Store) deleteCatalog(ctx context.Context, tx *sql.Tx, ids []string) error {
	// The rows of a file's other episodes go with it.
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_items WHERE range_of = ?`, id); err != nil {
			return err
		}
	}
	// Read before anything goes: a season's series may be among them.
	type leaving struct {
		kind, id, seriesID, tmdb, tvdb string
		season                         *int
	}
	var left []leaving
	for _, id := range ids {
		var l leaving
		var seriesID, tmdb, tvdb sql.NullString
		var season sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT c.kind, c.series_id, c.season_number,
				CASE c.kind WHEN 'movie' THEN c.tmdb ELSE s.tmdb END,
				CASE c.kind WHEN 'movie' THEN c.tvdb ELSE s.tvdb END
			FROM catalog_items c LEFT JOIN catalog_items s ON s.id = c.series_id
			WHERE c.id = ? AND c.kind IN ('movie', 'season')`, id).Scan(&l.kind, &seriesID, &season, &tmdb, &tvdb)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		l.id, l.seriesID, l.tmdb, l.tvdb = id, seriesID.String, tmdb.String, tvdb.String
		if season.Valid {
			n := int(season.Int64)
			l.season = &n
		}
		left = append(left, l)
	}
	now := time.Now()
	for _, l := range left {
		// A film's copy going while another stays (its file replaced, a
		// second version removed): the film didn't leave.
		if l.kind == "movie" && l.tmdb != "" {
			var other int
			if tx.QueryRowContext(ctx, `SELECT 1 FROM catalog_items WHERE kind = 'movie' AND tmdb = ?
				AND id NOT IN (SELECT value FROM json_each(?)) LIMIT 1`, l.tmdb, jsonList(ids)).Scan(&other) == nil {
				continue
			}
		}
		// A season going while the same one stays in another of the
		// series' items (a season folder merged, or split out): it didn't
		// leave.
		if l.kind == "season" && l.tmdb != "" && l.season != nil {
			var other int
			if tx.QueryRowContext(ctx, `SELECT 1 FROM catalog_items c JOIN catalog_items s ON s.id = c.series_id
				WHERE c.kind = 'season' AND c.season_number = ? AND s.tmdb = ?
					AND c.id NOT IN (SELECT value FROM json_each(?)) LIMIT 1`, *l.season, l.tmdb, jsonList(ids)).Scan(&other) == nil {
				continue
			}
		}
		if err := recordHistory(ctx, tx, "left", l.kind, l.id, l.seriesID, l.season, l.tmdb, l.tvdb, now); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_items WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// CatalogCounts counts the indexed titles, by kind.
func (s *Store) CatalogCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT kind, count(*) FROM catalog_items GROUP BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return nil, err
		}
		out[kind] = n
	}
	return out, rows.Err()
}

// CatalogUnmatched counts, by kind, the titles that can't be matched to
// TMDB later: films and series without a TMDB ID, seasons without their
// number, episodes without their season or episode number (episodes and
// seasons are matched by their show's ID and their numbers).
func (s *Store) CatalogUnmatched(ctx context.Context) (map[string]int, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT kind, count(*) FROM catalog_items
		WHERE (kind IN ('movie', 'series') AND tmdb IS NULL)
		   OR (kind = 'season' AND season_number IS NULL)
		   OR (kind = 'episode' AND (season_number IS NULL OR episode_number IS NULL))
		GROUP BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return nil, err
		}
		out[kind] = n
	}
	return out, rows.Err()
}

// CatalogState is where the catalog's sync stands, kept across restarts.
type CatalogState struct {
	// Pass counts full passes; titles carry the one that last saw them.
	Pass int64 `json:"pass"`
	// FullAt is when the last full pass started; ChangesAt, when the last
	// read of changes started (changes are read since then).
	FullAt    time.Time `json:"fullAt"`
	ChangesAt time.Time `json:"changesAt"`
}

// CatalogState returns the sync's state; zero before the first pass.
func (s *Store) CatalogState(ctx context.Context) (CatalogState, error) {
	var st CatalogState
	var raw []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'catalog-state'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(raw, &st)
}

// SetCatalogState saves the sync's state.
func (s *Store) SetCatalogState(ctx context.Context, st CatalogState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('catalog-state', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, raw)
	return err
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt64(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func nullInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

// CatalogByTMDB finds library titles of a kind (movie, series) by their
// TMDB IDs: TMDB ID → item ID, for those the library has.
func (s *Store) CatalogByTMDB(ctx context.Context, kind string, tmdbIDs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, tmdb := range tmdbIDs {
		var id string
		err := s.read.QueryRowContext(ctx, `SELECT id FROM catalog_items WHERE kind = ? AND tmdb = ? ORDER BY id LIMIT 1`,
			kind, tmdb).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[tmdb] = id
	}
	return out, nil
}

// CatalogEpisodes counts a series' episodes in the library, by season
// number.
func (s *Store) CatalogEpisodes(ctx context.Context, seriesID string) (map[int]int, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT season_number, count(*) FROM catalog_items
		WHERE kind = 'episode' AND series_id = ? AND season_number IS NOT NULL GROUP BY season_number`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int{}
	for rows.Next() {
		var season, n int
		if err := rows.Scan(&season, &n); err != nil {
			return nil, err
		}
		out[season] = n
	}
	return out, rows.Err()
}

// ListQuery is a library listing answered from the index.
type ListQuery struct {
	LibraryID string
	// ParentID, when set, lists a series' seasons or episodes, or a
	// season's episodes.
	ParentID string
	Kinds    []string // index kinds; empty: any
	// Genres (any of them, TMDB's), YearFrom and YearTo (0: no bound)
	// filter by what TMDB says of the title.
	Genres   []string
	YearFrom int
	YearTo   int
	// ProfileID, with Played, Favorite or InProgress, filters by what that
	// profile did with the titles.
	ProfileID  string
	Played     *bool
	Favorite   *bool
	InProgress bool
	// Access, when set, keeps only what the profile may see.
	Access *Access
	// Category, when set, keeps only its titles.
	Category *CategoryFilter
	// Sort is "name", "premiereDate", "addedAt", "communityRating", "rank",
	// "latest" (when the title or, for a series, its newest episode was
	// added; a film, when it first came, not its copy replaced) or "lastPlayed" (by the profile's ProfileID). Names, dates and
	// ratings are TMDB's, the index's only for a file TMDB doesn't know. A
	// Limit below 0 lists everything, for shuffling.
	Sort       string
	Descending bool
	Offset     int
	Limit      int
}

// fromTMDB is a column of a listed film's or series' TMDB page, in SQL
// (NULL for seasons, episodes, and files TMDB doesn't know): sort_name,
// release_date, rating or year, read from their index (SQLite would
// rather go through the table's own key, and read each page whole).
func fromTMDB(column string) string {
	return `(SELECT t.` + column + ` FROM catalog_titles t INDEXED BY catalog_titles_listing
		WHERE t.kind = catalog_items.kind AND t.tmdb = catalog_items.tmdb)`
}

// listKeys are the orders kept on the items (migrations 164, 166): the
// column, and the index that has it in the direction the site lists by.
var listKeys = map[string]struct {
	column, index string
	descending    bool
}{
	"name":            {"list_name", "catalog_items_by_name", false},
	"addedAt":         {"added_at", "catalog_items_by_added", true},
	"premiereDate":    {"list_date", "catalog_items_by_date", true},
	"communityRating": {"list_rating", "catalog_items_by_rating", true},
	// The later of its own date and its episodes' (either may be NULL,
	// which makes max of the two NULL); a film's own is the earlier of its
	// item's and its arrival's, as the valuation takes it (migration 166).
	"latest": {"list_latest", "catalog_items_by_latest", true},
}

// listOrder are the other orders, in SQL, worked out title by title.
var listOrder = map[string]string{
	// Its rank on the server (title_ranks), 1 the most valued.
	"rank": "(SELECT r.rank FROM title_ranks r WHERE r.title_key = catalog_items.title_key)",
}

// PeerItemPrefix starts the IDs listings give the films and series paired
// servers hold for us: "peer:" + the peer's ID + ":" + the title's key.
const PeerItemPrefix = "peer:"

// listedRows are the rows a listing reads, in SQL, under the name
// catalog_items: the index's items and, when paired servers hold films
// and series for us in the libraries of our menu (ROADMAP.md milestone 6),
// one row for each of those too (PeerItemPrefix), with what listings read
// of a row. Only those TMDB's page of is kept: there's nothing else to
// show of them. Never for a series' seasons or episodes, nor for a profile
// limited to some libraries or categories (rule 42: only what they have),
// nor in a genre the server leaves out (they're judged as titles no
// library has, rule 43: what isn't shown isn't counted). For a profile
// with an age limit, only trusted servers' (Access.TrustedOnly). The
// arguments returned go before the query's others.
func (s *Store) listedRows(ctx context.Context, q ListQuery) (string, []any, error) {
	if q.ParentID != "" || q.Access.Limited() || (len(q.Kinds) > 0 && !slices.Contains(q.Kinds, "movie") && !slices.Contains(q.Kinds, "series")) {
		return "catalog_items", nil, nil
	}
	var held bool
	if err := s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM peer_titles)`).Scan(&held); err != nil || !held {
		return "catalog_items", nil, err
	}
	genres, err := s.GenresLeftOut(ctx)
	if err != nil {
		return "", nil, err
	}
	notLeftOut, args := "", []any(nil)
	if !genres.None() {
		cond, a := leftOut("t.kind", "substr(t.title_key, length(t.kind) + 7)", genres)
		notLeftOut, args = " AND NOT "+cond, a
	}
	return `(SELECT id, kind, title_key, tmdb, library_id, series_id, season_id, sort_name, added_at, premiere_date, community_rating, year,
			list_name, list_date, list_rating, list_latest
			FROM catalog_items
		UNION ALL SELECT '` + PeerItemPrefix + `' || t.peer_id || ':' || t.title_key, t.kind, t.title_key, substr(t.title_key, length(t.kind) + 7),
			w.menu_id, NULL, NULL, t.title_key, t.added_at, NULL, NULL, NULL,
			coalesce((SELECT c.sort_name FROM catalog_titles c WHERE c.kind = t.kind AND c.tmdb = substr(t.title_key, length(t.kind) + 7)), lower(t.title_key)),
			(SELECT c.release_date FROM catalog_titles c WHERE c.kind = t.kind AND c.tmdb = substr(t.title_key, length(t.kind) + 7)),
			(SELECT c.rating FROM catalog_titles c WHERE c.kind = t.kind AND c.tmdb = substr(t.title_key, length(t.kind) + 7)),
			coalesce(min(t.added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived'
				AND h.tmdb = substr(t.title_key, length(t.kind) + 7) AND t.kind = 'movie')), t.added_at)
		FROM peer_titles t JOIN peers p ON p.id = t.peer_id AND ` + readPeer(q.Access.TrustedOnly()) + `
		JOIN peer_wants w ON w.peer_id = t.peer_id AND w.library_id = t.library_id
		WHERE t.kind IN ('movie', 'series') AND t.title_key LIKE t.kind || '/tmdb/%'
			AND EXISTS (SELECT 1 FROM catalog_titles c WHERE c.kind = t.kind AND c.tmdb = substr(t.title_key, length(t.kind) + 7)
				AND c.details IS NOT NULL)` + notLeftOut + `) AS catalog_items`, args, nil
}

// ListCatalog returns the item IDs of a listing's page, in order, a
// paired server's title by a PeerItemPrefix ID. What's missing a sort
// value comes last, whichever the order.
func (s *Store) ListCatalog(ctx context.Context, q ListQuery) ([]string, error) {
	if _, ok := listKeys[q.Sort]; ok {
		return s.listByKey(ctx, q)
	}
	order, ok := listOrder[q.Sort]
	var orderArgs []any
	if q.Sort == "lastPlayed" {
		// When the profile last played the title, or any of its episodes:
		// a film or an episode by its own key, a series or a season by its
		// own and its items'. Each looked up by key in what the profile
		// did (joined the other way, SQLite went through the profile's
		// whole history for every title: minutes on a large library).
		order, ok = `(CASE WHEN catalog_items.kind IN ('movie', 'episode') THEN
				(SELECT x.last_played_at FROM profile_titles x WHERE x.profile_id = ? AND x.title = catalog_items.title_key)
			ELSE (SELECT max(x.last_played_at) FROM profile_titles x WHERE x.profile_id = ? AND x.title IN
				(SELECT e.title_key FROM catalog_items e
					WHERE e.id = catalog_items.id OR e.series_id = catalog_items.id OR e.season_id = catalog_items.id)) END)`, true
		orderArgs = []any{q.ProfileID, q.ProfileID}
	}
	if !ok {
		return nil, fmt.Errorf("store: unknown sort %q", q.Sort)
	}
	where, args := q.where()
	from, fromArgs, err := s.listedRows(ctx, q)
	if err != nil {
		return nil, err
	}
	dir := "ASC"
	if q.Descending {
		dir = "DESC"
	}
	// One copy of each title (the same film in two libraries, 4K and HD):
	// pages and counts are of titles.
	query := `SELECT id FROM (SELECT id, sort_name, ` + order + ` AS o,
			row_number() OVER (PARTITION BY coalesce(title_key, id) ORDER BY id) AS copy
			FROM ` + from + ` WHERE ` + strings.Join(where, " AND ") + `)
		WHERE copy = 1 ORDER BY o IS NULL, o ` + dir + `, sort_name COLLATE NOCASE, id LIMIT ? OFFSET ?`
	all := append(append(append(orderArgs, fromArgs...), args...), q.Limit, q.Offset)
	return s.ids(ctx, query, all...)
}

// listByKey is ListCatalog for an order kept on the items (listKeys).
// Rows are read in order, from the order's index when the listing is of
// the index's films and series alone in its direction, and a title's
// copies after the first skipped: one with no other copy (most) is kept
// as it comes; for the others, the copy the listing keeps of the title
// (the lowest ID among those it has, as ListCatalog always kept) is
// looked up, by title, between reads. Reading stops once the page is
// full.
func (s *Store) listByKey(ctx context.Context, q ListQuery) ([]string, error) {
	if q.Limit == 0 {
		return nil, nil
	}
	key := listKeys[q.Sort]
	where, args := q.where()
	from, fromArgs, err := s.listedRows(ctx, q)
	if err != nil {
		return nil, err
	}
	dir := "ASC"
	if q.Descending {
		dir = "DESC"
	}
	table := from
	if from == "catalog_items" && q.Descending == key.descending && len(q.Kinds) > 0 &&
		!slices.ContainsFunc(q.Kinds, func(k string) bool { return k != "movie" && k != "series" }) {
		// SQLite would rather go through the kind's or the library's
		// index, then sort what it read: the whole library, for a page.
		table = "catalog_items INDEXED BY " + key.index
		where = append(where, "catalog_items.kind IN ('movie', 'series')")
	}
	// Whether the row is its title's only one, here or on a paired server.
	alone := `(catalog_items.title_key IS NULL OR (NOT EXISTS (SELECT 1 FROM catalog_items c
			WHERE c.title_key = catalog_items.title_key AND c.id <> catalog_items.id)`
	if from != "catalog_items" {
		alone += ` AND NOT EXISTS (SELECT 1 FROM peer_titles y WHERE y.title_key = catalog_items.title_key
			AND '` + PeerItemPrefix + `' || y.peer_id || ':' || y.title_key <> catalog_items.id)`
	}
	alone += `))`
	// A listing of all reads every row: the titles with copies, found at
	// once, cost less than looking for each row's.
	var copies map[string]bool
	if q.Limit < 0 {
		alone = "0"
		if copies, err = s.titlesWithCopies(ctx, from != "catalog_items"); err != nil {
			return nil, err
		}
	}
	query := `SELECT id, coalesce(title_key, id), ` + alone + ` FROM ` + table + ` WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY ` + key.column + ` IS NULL, ` + key.column + ` ` + dir + `, sort_name COLLATE NOCASE, id LIMIT ? OFFSET ?`
	type row struct {
		id, title string
		alone     bool
	}
	var out []string
	kept := map[string]string{} // title: the copy the listing keeps, when it has others
	listed := map[string]bool{}
	skip := q.Offset
	// A first read of what the page needs and some more, for the copies
	// skipped, then larger ones; everything at once for a listing of all.
	chunk, start := q.Offset+q.Limit+16, 0
	if q.Limit < 0 {
		chunk = -1
	}
	for {
		var read []row
		rows, err := s.read.QueryContext(ctx, query, append(append(append([]any{}, fromArgs...), args...), chunk, start)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.title, &r.alone); err != nil {
				rows.Close()
				return nil, err
			}
			if copies != nil {
				r.alone = !copies[r.title]
			}
			read = append(read, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		var ask []string
		for _, r := range read {
			if _, ok := kept[r.title]; !ok && !r.alone {
				kept[r.title] = ""
				ask = append(ask, r.title)
			}
		}
		if err := s.keptCopies(ctx, from, fromArgs, where, args, ask, kept); err != nil {
			return nil, err
		}
		for _, r := range read {
			if listed[r.title] || (!r.alone && kept[r.title] != r.id) {
				continue
			}
			listed[r.title] = true
			if skip > 0 {
				skip--
				continue
			}
			out = append(out, r.id)
			if len(out) == q.Limit {
				return out, nil
			}
		}
		if chunk < 0 || len(read) < chunk {
			return out, nil
		}
		start += chunk
		chunk *= 2
	}
}

// titlesWithCopies are the titles the index has more than one row of,
// counting paired servers' when peers is set.
func (s *Store) titlesWithCopies(ctx context.Context, peers bool) (map[string]bool, error) {
	from := `SELECT title_key FROM catalog_items WHERE title_key IS NOT NULL`
	if peers {
		from += ` UNION ALL SELECT title_key FROM peer_titles`
	}
	keys, err := s.ids(ctx, `SELECT title_key FROM (`+from+`) GROUP BY title_key HAVING count(*) > 1`)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out, nil
}

// keptCopies puts in kept, for each of titles, the copy a listing keeps:
// the lowest ID among those it has.
func (s *Store) keptCopies(ctx context.Context, from string, fromArgs []any, where []string, args []any, titles []string, kept map[string]string) error {
	for len(titles) > 0 {
		n := min(len(titles), 500)
		batch := titles[:n]
		titles = titles[n:]
		a := append(append([]any{}, fromArgs...), args...)
		for _, t := range batch {
			a = append(a, t)
		}
		rows, err := s.read.QueryContext(ctx, `SELECT title_key, min(id) FROM `+from+` WHERE `+strings.Join(where, " AND ")+`
			AND title_key IN (`+marks(n)+`) GROUP BY title_key`, a...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t, id string
			if err := rows.Scan(&t, &id); err != nil {
				rows.Close()
				return err
			}
			kept[t] = id
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// CatalogIDs lists every item a listing has, in no order, copies of a
// title included: the quickest way to know which items a profile may see.
func (s *Store) CatalogIDs(ctx context.Context, q ListQuery) ([]string, error) {
	where, args := q.where()
	return s.ids(ctx, `SELECT id FROM catalog_items WHERE `+strings.Join(where, " AND "), args...)
}

// CountCatalog counts the titles a listing has in all.
func (s *Store) CountCatalog(ctx context.Context, q ListQuery) (int, error) {
	where, args := q.where()
	from, fromArgs, err := s.listedRows(ctx, q)
	if err != nil {
		return 0, err
	}
	var n int
	err = s.read.QueryRowContext(ctx, `SELECT count(DISTINCT coalesce(title_key, id)) FROM `+from+` WHERE `+
		strings.Join(where, " AND "), append(fromArgs, args...)...).Scan(&n)
	return n, err
}

// where is the listing's conditions on catalog_items.
func (q ListQuery) where() ([]string, []any) {
	where := []string{"1 = 1"}
	var args []any
	if q.LibraryID != "" {
		where, args = append(where, "library_id = ?"), append(args, q.LibraryID)
	}
	if q.ParentID != "" {
		where, args = append(where, "(series_id = ? OR season_id = ?)"), append(args, q.ParentID, q.ParentID)
	}
	in := func(column string, values []string) {
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(values)), ", ")
		where = append(where, column+" IN ("+marks+")")
		for _, v := range values {
			args = append(args, v)
		}
	}
	if len(q.Kinds) > 0 {
		in("kind", q.Kinds)
	}
	if len(q.Genres) > 0 {
		where = append(where, `EXISTS (SELECT 1 FROM catalog_details_genres g
			WHERE g.kind = catalog_items.kind AND g.tmdb = catalog_items.tmdb AND g.name IN (`+marks(len(q.Genres))+`))`)
		for _, v := range q.Genres {
			args = append(args, v)
		}
	}
	// What the profile did with the title, through its key.
	mine := func(cond string) string {
		return "EXISTS (SELECT 1 FROM profile_titles x WHERE x.profile_id = ? AND x.title = catalog_items.title_key AND " + cond + ")"
	}
	// A series' or a season's episodes, each title once, through the series
	// or season index ("+e.kind": SQLite would rather use the kind index,
	// and go through every episode of the library for each title).
	episodes := func(col, join string) string {
		return `(SELECT count(DISTINCT e.title_key) FROM catalog_items e ` + join + `
			WHERE e.` + col + ` = catalog_items.id AND +e.kind = 'episode')`
	}
	played := `JOIN profile_titles x ON x.profile_id = ? AND x.title = e.title_key AND x.played = 1`
	started := `JOIN profile_titles x ON x.profile_id = ? AND x.title = e.title_key AND x.position_ms > 0`
	// Whether the profile did something (cond, on x) with one of a
	// series' episodes, looked up the other way: in its history, under
	// the series' key (an episode's key is its series' key, then its
	// numbers), one seek for each series. An episode the index can't name
	// so has a key of its own (item/…): those of the history are looked
	// up in the index, once for the whole listing. Counting each series'
	// episodes instead went through every episode of the library.
	//
	// A series is judged on the episodes of all its rows (thisSeries):
	// two copies in the library, each with episodes the other hasn't, and
	// a paired server's row, which has none in the index. So a title isn't
	// both watched and not as the listing keeps one of its rows.
	thisSeries := `(e.series_id = catalog_items.id OR e.series_id IN (SELECT s.id FROM catalog_items s
		WHERE s.title_key = catalog_items.title_key AND s.kind = 'series'))`
	seriesEpisode := func(cond string) string {
		return `(EXISTS (SELECT 1 FROM profile_titles x
				WHERE x.profile_id = ? AND x.title > catalog_items.title_key || '/' AND x.title < catalog_items.title_key || '0'
				AND ` + cond + ` AND EXISTS (SELECT 1 FROM catalog_items e
					WHERE e.title_key = x.title AND ` + thisSeries + ` AND e.kind = 'episode'))
			OR EXISTS (SELECT 1 FROM catalog_items s WHERE (s.id = catalog_items.id
					OR s.title_key = catalog_items.title_key)
				AND s.id IN (SELECT e.series_id FROM profile_titles x
				CROSS JOIN catalog_items e ON e.title_key = x.title
				WHERE x.profile_id = ? AND x.title >= 'item/' AND x.title < 'item0' AND ` + cond + `
				AND e.kind = 'episode' AND e.series_id IS NOT NULL)))`
	}
	if q.Played != nil {
		// A series or a season is watched once all its episodes are. For
		// a series: one is watched (which tells most series apart at
		// once), and none with a key isn't.
		seasonAll := "(" + episodes("season_id", "") + " > 0 AND " + episodes("season_id", "") + " = " + episodes("season_id", played) + ")"
		seriesAll := "(" + seriesEpisode("x.played = 1") + ` AND NOT EXISTS (SELECT 1 FROM catalog_items e
				WHERE ` + thisSeries + ` AND +e.kind = 'episode' AND e.title_key IS NOT NULL
				AND NOT EXISTS (SELECT 1 FROM profile_titles x WHERE x.profile_id = ? AND x.title = e.title_key AND x.played = 1)))`
		cond := `(CASE catalog_items.kind WHEN 'series' THEN ` + seriesAll + `
			WHEN 'season' THEN ` + seasonAll + `
			ELSE ` + mine("x.played = 1") + ` END)`
		if !*q.Played {
			cond = "NOT " + cond
		}
		where, args = append(where, cond), append(args, q.ProfileID, q.ProfileID, q.ProfileID, q.ProfileID, q.ProfileID)
	}
	if q.Favorite != nil {
		cond := mine("x.favorite = 1")
		if !*q.Favorite {
			cond = "NOT " + cond
		}
		where, args = append(where, cond), append(args, q.ProfileID)
	}
	if q.InProgress {
		// A series or a season, when one of its episodes is.
		cond := `(CASE catalog_items.kind WHEN 'series' THEN ` + seriesEpisode("x.position_ms > 0") + `
			WHEN 'season' THEN ` + episodes("season_id", started) + ` > 0
			ELSE ` + mine("x.position_ms > 0") + ` END)`
		where, args = append(where, cond), append(args, q.ProfileID, q.ProfileID, q.ProfileID, q.ProfileID)
	}
	year := "coalesce(" + fromTMDB("year") + ", year)"
	if q.YearFrom > 0 {
		where, args = append(where, year+" >= ?"), append(args, q.YearFrom)
	}
	if q.YearTo > 0 {
		where, args = append(where, year+" <= ?"), append(args, q.YearTo)
	}
	if q.Access != nil {
		cond, a := q.Access.itemAllowed("catalog_items")
		where, args = append(where, cond), append(args, a...)
	}
	if q.Category != nil {
		cond, a := q.Category.itemIn("catalog_items")
		where, args = append(where, cond), append(args, a...)
	}
	return where, args
}

// GenreCount is a genre, with how many titles have it.
type GenreCount struct {
	Name  string
	Count int
}

// CatalogGenres lists the genres (TMDB's) of a library's films and series
// (any library's, with libraryID empty), within a category when one is
// given, counting only what access lets the profile see, by name. A
// request that keeps nothing out reads the counts kept by triggers
// (migration 169); the others count on the spot.
func (s *Store) CatalogGenres(ctx context.Context, libraryID string, category *CategoryFilter, access *Access) ([]GenreCount, error) {
	if category == nil && access.Unrestricted() {
		out, ok, err := s.keptGenres(ctx, libraryID)
		if err != nil || ok {
			return out, err
		}
	}
	where := []string{"catalog_items.kind IN ('movie', 'series')"}
	var args []any
	if libraryID != "" {
		where, args = append(where, "catalog_items.library_id = ?"), append(args, libraryID)
	}
	if category != nil {
		cond, a := category.itemIn("catalog_items")
		where, args = append(where, cond), append(args, a...)
	}
	if access != nil {
		cond, a := access.itemAllowed("catalog_items")
		where, args = append(where, cond), append(args, a...)
	}
	from, fromArgs, err := s.listedRows(ctx, ListQuery{Access: access})
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT g.name, count(DISTINCT g.kind || g.tmdb)
		FROM `+from+` JOIN catalog_details_genres g ON g.kind = catalog_items.kind AND g.tmdb = catalog_items.tmdb
		WHERE `+strings.Join(where, " AND ")+`
		GROUP BY g.name`, append(fromArgs, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GenreCount{}
	for rows.Next() {
		var g GenreCount
		if err := rows.Scan(&g.Name, &g.Count); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	// By name, accents aside.
	slices.SortFunc(out, func(a, b GenreCount) int { return strings.Compare(SortName(a.Name), SortName(b.Name)) })
	return out, rows.Err()
}

// keptGenres reads the genre counts kept by triggers (migration 169) for
// a whole library, or for all of them when libraryID is empty. They count
// this server's items alone, so a paired server holding titles for us
// sends the caller back to counting; ok says whether they were read.
func (s *Store) keptGenres(ctx context.Context, libraryID string) ([]GenreCount, bool, error) {
	var held bool
	if err := s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM peer_titles)`).Scan(&held); err != nil || held {
		return nil, false, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT name, titles FROM catalog_genre_counts WHERE library_id = ?`, libraryID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []GenreCount{}
	for rows.Next() {
		var g GenreCount
		if err := rows.Scan(&g.Name, &g.Count); err != nil {
			return nil, false, err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	// By name, accents aside, as the counted list is.
	slices.SortFunc(out, func(a, b GenreCount) int { return strings.Compare(SortName(a.Name), SortName(b.Name)) })
	return out, true, nil
}

// RealItem is the library item that holds an index row: the row itself,
// or, for an episode of a file holding several, the file's item.
func (s *Store) RealItem(ctx context.Context, id string) string {
	var of sql.NullString
	if err := s.read.QueryRowContext(ctx, `SELECT range_of FROM catalog_items WHERE id = ?`, id).Scan(&of); err == nil && of.Valid {
		return of.String
	}
	return id
}

// RangeKeys are the title keys of the episodes a file holds after its
// first (its item's rows, range_of), for marking them all watched.
func (s *Store) RangeKeys(ctx context.Context, item string) ([]string, error) {
	var out []string
	err := s.each(ctx, func(rows *sql.Rows) error {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		out = append(out, key)
		return nil
	}, `SELECT title_key FROM catalog_items WHERE range_of = ? AND title_key IS NOT NULL ORDER BY episode_number`, item)
	return out, err
}

// SharedFiles says, of these episode keys, which are held by the same file
// as an earlier one: by key, the key of the file's first episode, both as
// they were asked. A key by numbers is the episode's ID's when TMDB's is
// known, as the library's files are keyed then (PlaceTitle).
func (s *Store) SharedFiles(ctx context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	asked := map[string]string{} // as the library keys it → as asked
	for _, k := range keys {
		asked[k] = k
		if r, ok := ParseTitleKey(k); ok && r.Kind == "episode" && r.EpisodeID == 0 {
			placed, err := s.PlaceTitle(ctx, r)
			if err != nil {
				return nil, err
			}
			if placed.EpisodeID > 0 {
				asked[placed.Key()] = k
			}
		}
	}
	library := make([]string, 0, len(asked))
	for k := range asked {
		library = append(library, k)
	}
	err := s.each(ctx, func(rows *sql.Rows) error {
		var key, first string
		if err := rows.Scan(&key, &first); err != nil {
			return err
		}
		if a, ok := asked[key]; ok {
			if f, ok := asked[first]; ok {
				out[a] = f
			}
		}
		return nil
	}, `SELECT r.title_key, f.title_key FROM json_each(?) j
		JOIN catalog_items r ON r.title_key = j.value AND r.range_of IS NOT NULL
		JOIN catalog_items f ON f.id = r.range_of AND f.title_key IS NOT NULL`, jsonList(library))
	return out, err
}

// ItemDescription names a catalog item in words, for the control panel's
// live view: "Name (year)" for a film, "Series · S1 E2 · Name" for an
// episode; "" when it isn't in the catalog.
func (s *Store) ItemDescription(ctx context.Context, id string) string {
	var name, series sql.NullString
	var year, season, episode sql.NullInt64
	var kind string
	// TMDB's names when known, else Overfin's reading of the file's.
	err := s.read.QueryRowContext(ctx, `SELECT i.kind, coalesce(t.name, i.name), coalesce(t.year, i.year), i.season_number, i.episode_number,
			coalesce(st.name, se.name)
		FROM catalog_items i
		LEFT JOIN catalog_titles t ON i.kind = 'movie' AND t.kind = 'movie' AND t.tmdb = i.tmdb
		LEFT JOIN catalog_items se ON se.id = i.series_id
		LEFT JOIN catalog_titles st ON st.kind = 'series' AND st.tmdb = se.tmdb
		WHERE i.id = ?`, id).
		Scan(&kind, &name, &year, &season, &episode, &series)
	if err != nil {
		return ""
	}
	if kind == "episode" && series.Valid {
		num := ""
		if season.Valid && episode.Valid {
			num = fmt.Sprintf("S%d E%d · ", season.Int64, episode.Int64)
		}
		return series.String + " · " + num + name.String
	}
	if year.Valid && year.Int64 > 0 {
		return fmt.Sprintf("%s (%d)", name.String, year.Int64)
	}
	return name.String
}

// FileDurations are the real lengths of the files of these items (a film's
// or an episode's, a file of several episodes' for each of them), in
// milliseconds, as their copies were read: its first version's for an item
// of several. An item without a copy read isn't in it.
func (s *Store) FileDurations(ctx context.Context, items []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(items) == 0 {
		return out, nil
	}
	err := s.each(ctx, func(rows *sql.Rows) error {
		var id string
		var ms int64
		if err := rows.Scan(&id, &ms); err != nil {
			return err
		}
		if _, seen := out[id]; !seen {
			out[id] = ms
		}
		return nil
	}, `SELECT c.id, cc.duration_ms FROM json_each(?) j
		JOIN catalog_items c ON c.id = j.value
		JOIN catalog_copies cc ON cc.item_id = coalesce(c.range_of, c.id)
		WHERE cc.duration_ms > 0
		ORDER BY c.id, cc.position, cc.place`, jsonList(items))
	return out, err
}
