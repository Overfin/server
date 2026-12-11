package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
)

// Personal is what a profile has done with a title.
type Personal struct {
	// Title is the title's key (TitleKeys); ItemID, the library item it was
	// last seen as.
	Title        string
	ItemID       string
	PositionMs   int64
	Played       bool
	PlayCount    int
	LastPlayedAt time.Time // zero: never
	Favorite     bool
}

// TitleKeys gives library items their title's key, which names the title
// itself rather than one of its copies: "movie/tmdb/949",
// "series/tmdb/1399/e63056". An item the index can't name that way (no
// external ID, no numbers, or not indexed) keeps a key of its own,
// "item/<id>". Keys are computed in the index (RefreshTitleKeys).
func (s *Store) TitleKeys(ctx context.Context, itemIDs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range itemIDs {
		// A paired server's title, as listings give it: its key.
		if rest, ok := strings.CutPrefix(id, PeerItemPrefix); ok {
			if _, key, ok := strings.Cut(rest, ":"); ok {
				out[id] = key
				continue
			}
		}
		var key sql.NullString
		err := s.read.QueryRowContext(ctx, `SELECT title_key FROM catalog_items WHERE id = ?`, id).Scan(&key)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		out[id] = key.String
		if !key.Valid {
			out[id] = "item/" + id
		}
	}
	return out, nil
}

// TitleKeysReady reports whether every indexed item has its title key
// (RefreshTitleKeys ran since the last items arrived).
func (s *Store) TitleKeysReady(ctx context.Context) (bool, error) {
	var missing int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM catalog_items WHERE title_key IS NULL`).Scan(&missing)
	return missing == 0, err
}

// showKey is a show's key from its external IDs, in SQL: TMDB, else TVDB,
// else IMDb; NULL without any.
const showKey = `CASE WHEN s.tmdb IS NOT NULL THEN 'series/tmdb/' || s.tmdb
	WHEN s.tvdb IS NOT NULL THEN 'series/tvdb/' || s.tvdb
	WHEN s.imdb IS NOT NULL THEN 'series/imdb/' || s.imdb END`

// RefreshTitleKeys computes every indexed item's title key: a film or a
// show by the first external ID it has (TMDB, then TVDB for shows, then
// IMDb), a season by its show's key and its number, an episode by TMDB's ID
// of what its numbers are in TMDB's own order, else by its show's key and its
// numbers, and any item that can't be named so by its own ID. Where a chosen
// order shows the episodes follows. Anything missing (an ID, a
// number) makes the whole key NULL, which falls back to the item's own.
func (s *Store) RefreshTitleKeys(ctx context.Context) error {
	// Specials whose file names give other titles than their numbers do go
	// by their titles (matchSpecials).
	if err := s.matchSpecials(ctx); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE catalog_items SET title_key = coalesce(
		(SELECT k.title_key FROM special_keys k WHERE k.item_id = catalog_items.id AND catalog_items.kind = 'episode'), CASE
		WHEN kind = 'movie' THEN CASE WHEN tmdb IS NOT NULL THEN 'movie/tmdb/' || tmdb
			WHEN imdb IS NOT NULL THEN 'movie/imdb/' || imdb END
		WHEN kind = 'series' THEN (SELECT `+showKey+` FROM catalog_items s WHERE s.id = catalog_items.id)
		WHEN kind = 'season' THEN (SELECT `+showKey+` FROM catalog_items s
			WHERE s.id = catalog_items.series_id AND s.kind = 'series') || '/s' || season_number
		WHEN kind = 'episode' THEN coalesce((SELECT 'series/tmdb/' || s.tmdb || '/e' || e.tmdb_id FROM catalog_items s
				JOIN own_episodes e ON e.series = s.tmdb AND e.season = catalog_items.season_number AND e.episode = catalog_items.episode_number
				WHERE s.id = catalog_items.series_id AND s.kind = 'series'),
			(SELECT `+showKey+` FROM catalog_items s
				WHERE s.id = catalog_items.series_id AND s.kind = 'series') || '/s' || season_number || '/e' || episode_number)
		END, 'item/' || id)`)
	if err != nil {
		return err
	}
	return s.showOrderedFiles(ctx)
}

// showOrderedFiles says where the chosen orders put the series' files, new
// ones included.
func (s *Store) showOrderedFiles(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT series FROM series_orders`)
	if err != nil {
		return err
	}
	var ordered []string
	for rows.Next() {
		var series string
		if err := rows.Scan(&series); err != nil {
			rows.Close()
			return err
		}
		ordered = append(ordered, series)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ordered) == 0 {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, series := range ordered {
		if err := showFiles(ctx, tx, series); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MergePersonal adds what a profile did with titles to what's kept, the
// way two copies of one title add up: watched if either is, the furthest
// position, the most plays, the latest play, a favorite if either is.
func (s *Store) MergePersonal(ctx context.Context, profileID string, states []Personal) error {
	states, err := s.ownKeys(ctx, states)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := mergePersonal(ctx, tx, profileID, states); err != nil {
		return err
	}
	return tx.Commit()
}

// ownKeys names what's brought in by the keys kept here: a key TMDB
// replaced by the new one, an episode by its own key.
func (s *Store) ownKeys(ctx context.Context, states []Personal) ([]Personal, error) {
	states = slices.Clone(states)
	for i := range states {
		states[i].Title = s.CurrentKey(ctx, states[i].Title)
	}
	// What's brought in names episodes by their numbers.
	for i, p := range states {
		if r, ok := ParseTitleKey(p.Title); ok && r.Kind == "episode" {
			key, err := s.ownEpisodeKey(ctx, r)
			if err != nil {
				return nil, err
			}
			states[i].Title = key
		}
	}
	return states, nil
}

// mergePersonal merges states, already under the keys kept here, in tx.
func mergePersonal(ctx context.Context, tx *sql.Tx, profileID string, states []Personal) error {
	// Plays brought in are real plays (played_at).
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO profile_titles (profile_id, title, item_id, position_ms,
		played, play_count, last_played_at, played_at, favorite, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (profile_id, title) DO UPDATE SET
			item_id = coalesce(excluded.item_id, item_id),
			position_ms = max(position_ms, excluded.position_ms),
			played = max(played, excluded.played),
			play_count = max(play_count, excluded.play_count),
			last_played_at = nullif(max(coalesce(last_played_at, 0), coalesce(excluded.last_played_at, 0)), 0),
			played_at = nullif(max(coalesce(played_at, 0), coalesce(excluded.played_at, 0)), 0),
			favorite = max(favorite, excluded.favorite),
			updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, p := range states {
		var last any
		if !p.LastPlayedAt.IsZero() {
			last = p.LastPlayedAt.Unix()
		}
		if _, err := stmt.ExecContext(ctx, profileID, p.Title, nullString(p.ItemID), p.PositionMs,
			boolInt(p.Played), p.PlayCount, last, last, boolInt(p.Favorite), now); err != nil {
			return err
		}
	}
	return nil
}

// PersonalStates returns what a profile did with these titles, by title
// key; titles it never touched are left out. A few hundred at a time, in
// one query each.
func (s *Store) PersonalStates(ctx context.Context, profileID string, titles []string) (map[string]Personal, error) {
	out := map[string]Personal{}
	// A key under a TMDB ID TMDB removed is read under the new one's, and
	// answered under the key asked.
	asked := map[string][]string{}
	current := make([]string, 0, len(titles))
	for _, t := range titles {
		if c := s.CurrentKey(ctx, t); c != t {
			asked[c] = append(asked[c], t)
			t = c
		}
		current = append(current, t)
	}
	titles = current
	for start := 0; start < len(titles); start += batchChunk {
		chunk := titles[start:min(start+batchChunk, len(titles))]
		rows, err := s.read.QueryContext(ctx, `SELECT title, item_id, position_ms, played, play_count, last_played_at, favorite
			FROM profile_titles WHERE profile_id = ? AND title IN (`+marks(len(chunk))+`)`, append([]any{profileID}, anys(chunk)...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p Personal
			var item sql.NullString
			var played, favorite int
			var last sql.NullInt64
			if err := rows.Scan(&p.Title, &item, &p.PositionMs, &played, &p.PlayCount, &last, &favorite); err != nil {
				rows.Close()
				return nil, err
			}
			p.ItemID, p.Played, p.Favorite = item.String, played == 1, favorite == 1
			if last.Valid && last.Int64 > 0 {
				p.LastPlayedAt = time.Unix(last.Int64, 0)
			}
			out[p.Title] = p
			for _, t := range asked[p.Title] {
				q := p
				q.Title = t
				out[t] = q
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AllPersonal returns everything kept about a profile's titles, for its
// data download.
func (s *Store) AllPersonal(ctx context.Context, profileID string) ([]Personal, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT title, coalesce(item_id, ''), position_ms, played, play_count,
		coalesce(last_played_at, 0), favorite FROM profile_titles WHERE profile_id = ? ORDER BY title`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Personal{}
	for rows.Next() {
		var p Personal
		var played, favorite int
		var last int64
		if err := rows.Scan(&p.Title, &p.ItemID, &p.PositionMs, &played, &p.PlayCount, &last, &favorite); err != nil {
			return nil, err
		}
		p.Played, p.Favorite = played == 1, favorite == 1
		if last > 0 {
			p.LastPlayedAt = time.Unix(last, 0)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecordPlay records where a profile is in a title: at positionMs, or
// finished (watched once more: its position goes back to the start).
// itemID is "" for a title played without a copy here (a paired server's):
// the item it was last seen as here stays, as with SetPlayed.
func (s *Store) RecordPlay(ctx context.Context, profileID, title, itemID string, positionMs int64, finished bool, at time.Time) error {
	title = s.CurrentKey(ctx, title)
	if finished {
		_, err := s.db.ExecContext(ctx, `INSERT INTO profile_titles (profile_id, title, item_id, position_ms,
			played, play_count, last_played_at, played_at, updated_at) VALUES (?, ?, ?, 0, 1, 1, ?4, ?4, ?5)
			ON CONFLICT (profile_id, title) DO UPDATE SET item_id = coalesce(excluded.item_id, item_id), position_ms = 0, played = 1,
				play_count = play_count + 1, last_played_at = excluded.last_played_at, played_at = excluded.played_at,
				updated_at = excluded.updated_at`,
			profileID, title, nullString(itemID), at.Unix(), at.Unix())
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO profile_titles (profile_id, title, item_id, position_ms,
		last_played_at, played_at, updated_at) VALUES (?1, ?2, ?3, ?4, ?5, ?5, ?6)
		ON CONFLICT (profile_id, title) DO UPDATE SET item_id = coalesce(excluded.item_id, item_id), position_ms = excluded.position_ms,
			last_played_at = excluded.last_played_at, played_at = excluded.played_at, updated_at = excluded.updated_at`,
		profileID, title, nullString(itemID), positionMs, at.Unix(), at.Unix())
	return err
}

// SetPlayed marks titles (title key → item ID, "" for a title no library
// has) watched or not. Watched, a
// title's position goes back to the start and it counts as played at
// least once; not watched, its position and count start over, and its
// last play goes back to its last real one (played_at): a title marked
// watched by mistake, never played, leaves History (decided 2026-12-10).
func (s *Store) SetPlayed(ctx context.Context, profileID string, titles map[string]string, played bool, at time.Time) error {
	titles = s.currentKeyMap(ctx, titles)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for title, itemID := range titles {
		var q string
		if played {
			q = `INSERT INTO profile_titles (profile_id, title, item_id, played, play_count, last_played_at, updated_at)
				VALUES (?, ?, ?, 1, 1, ?, ?)
				ON CONFLICT (profile_id, title) DO UPDATE SET item_id = coalesce(excluded.item_id, item_id), played = 1, position_ms = 0,
					play_count = max(play_count, 1), last_played_at = excluded.last_played_at, updated_at = excluded.updated_at`
		} else {
			q = `INSERT INTO profile_titles (profile_id, title, item_id, last_played_at, updated_at) VALUES (?, ?, ?, NULL, ?)
				ON CONFLICT (profile_id, title) DO UPDATE SET item_id = coalesce(excluded.item_id, item_id), played = 0, position_ms = 0,
					play_count = 0, last_played_at = played_at, updated_at = excluded.updated_at`
		}
		args := []any{profileID, title, nullString(itemID), at.Unix(), at.Unix()}
		if !played {
			args = []any{profileID, title, nullString(itemID), at.Unix()}
		}
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetFavorite marks a title a favorite of the profile, or not.
func (s *Store) SetFavorite(ctx context.Context, profileID, title, itemID string, favorite bool, at time.Time) error {
	title = s.CurrentKey(ctx, title)
	_, err := s.db.ExecContext(ctx, `INSERT INTO profile_titles (profile_id, title, item_id, favorite, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (profile_id, title) DO UPDATE SET item_id = coalesce(excluded.item_id, item_id), favorite = excluded.favorite,
			updated_at = excluded.updated_at`, profileID, title, nullString(itemID), boolInt(favorite), at.Unix())
	return err
}

// CatalogEpisodeIDs lists the episodes the index has under a series or a
// season.
func (s *Store) CatalogEpisodeIDs(ctx context.Context, parentID string) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id FROM catalog_items WHERE kind = 'episode'
		AND (series_id = ? OR season_id = ?)`, parentID, parentID)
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

// inProgressRows are a profile's titles in the middle (its ID the only
// argument): the item each was last seen as, if the index still has it,
// else another copy of the same title (a title's state outlives its files
// and the server they were on), else the item as kept (kinds the index
// doesn't hold); when, its series and kind as the index knows them.
const inProgressRows = `SELECT coalesce(a.id, b.id, pt.item_id) AS id, pt.last_played_at AS at, pt.title AS title,
		coalesce(a.series_id, b.series_id) AS series, coalesce(a.kind, b.kind) AS kind
	FROM profile_titles pt
	LEFT JOIN catalog_items a ON a.id = pt.item_id
	LEFT JOIN catalog_items b ON a.id IS NULL AND b.id =
		(SELECT x.id FROM catalog_items x WHERE x.title_key = pt.title ORDER BY x.id LIMIT 1)
	WHERE pt.profile_id = ? AND pt.position_ms > 0 AND coalesce(a.id, b.id, pt.item_id) IS NOT NULL`

// InProgress lists the items a profile is in the middle of, the last
// played first: Continue Watching. A title watched before and started
// again is in the middle too. kinds, when set, keeps those the index knows
// as one of them.
func (s *Store) InProgress(ctx context.Context, profileID string, kinds []string, offset, limit int) ([]string, error) {
	q := `SELECT id FROM (` + inProgressRows + `)`
	args := []any{profileID}
	if len(kinds) > 0 {
		q += ` WHERE kind IN (` + marks(len(kinds)) + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	q += ` ORDER BY at DESC, title LIMIT ? OFFSET ?`
	return s.ids(ctx, q, append(args, limit, offset)...)
}

// nextUpCTEs define next(series, at, id): for each series a profile
// watched an episode of (its ID the two arguments), the next episode the
// library has that it hasn't watched (id NULL when there's none), and
// when it last watched one. Specials (season 0) come next only after a
// special.
const nextUpCTEs = `watched AS (
		SELECT e.series_id AS series, coalesce(e.shown_season, e.season_number) AS sn, coalesce(e.shown_episode, e.episode_number) AS en, pt.last_played_at AS at,
			row_number() OVER (PARTITION BY e.series_id
				ORDER BY pt.last_played_at DESC, coalesce(e.shown_season, e.season_number) DESC, coalesce(e.shown_episode, e.episode_number) DESC) AS r
		FROM profile_titles pt
		JOIN catalog_items e ON e.title_key = pt.title AND e.kind = 'episode'
		WHERE pt.profile_id = ? AND pt.played = 1 AND e.series_id IS NOT NULL
			AND e.season_number IS NOT NULL AND e.episode_number IS NOT NULL
	), next AS (
		SELECT w.series, w.at, (SELECT n.id FROM catalog_items n
			WHERE n.kind = 'episode' AND n.series_id = w.series
				AND (coalesce(n.shown_season, n.season_number) > w.sn OR (coalesce(n.shown_season, n.season_number) = w.sn
					AND coalesce(n.shown_episode, n.episode_number) > w.en))
				AND (coalesce(n.shown_season, n.season_number) > 0 OR w.sn = 0)
				AND NOT EXISTS (SELECT 1 FROM profile_titles x
					WHERE x.profile_id = ? AND x.title = n.title_key AND x.played = 1)
			ORDER BY coalesce(n.shown_season, n.season_number), coalesce(n.shown_episode, n.episode_number), n.id LIMIT 1) AS id
		FROM watched w WHERE w.r = 1
	)`

// NextUp lists, for each series a profile watched an episode of, the next
// episode the library has that it hasn't watched, the series watched last
// first. seriesID, when set, keeps that series only.
func (s *Store) NextUp(ctx context.Context, profileID, seriesID string, offset, limit int) ([]string, error) {
	filter := ""
	args := []any{profileID, profileID}
	if seriesID != "" {
		filter = ` AND series = ?`
		args = append(args, seriesID)
	}
	q := `WITH ` + nextUpCTEs + ` SELECT id FROM next WHERE id IS NOT NULL` + filter + ` ORDER BY at DESC, id LIMIT ? OFFSET ?`
	return s.ids(ctx, q, append(args, limit, offset)...)
}

// ContinueWatching lists what a profile is in the middle of and the next
// episode of each series it follows, together, the last watched first. A
// series shows once: an episode in the middle stands for it, rather than
// its next one.
func (s *Store) ContinueWatching(ctx context.Context, profileID string, offset, limit int) ([]string, error) {
	q := `WITH ` + nextUpCTEs + `, resume AS (` + inProgressRows + `)
		SELECT id FROM (
			SELECT id, at FROM resume
			UNION ALL
			SELECT id, at FROM next WHERE id IS NOT NULL
				AND series NOT IN (SELECT series FROM resume WHERE series IS NOT NULL)
		) ORDER BY at DESC, id LIMIT ? OFFSET ?`
	return s.ids(ctx, q, profileID, profileID, profileID, limit, offset)
}

// History lists, by title key, the films and episodes a profile played,
// the last played first: one line each, at its last play (only the last is
// kept, so a title watched again moves up; one marked watched by hand
// counts from then). Series and seasons aren't lines of their own; a
// title without a date (a history copied without one) isn't listed, nor
// one that merges wrote 0 for (before they kept no date as none).
func (s *Store) History(ctx context.Context, profileID string, offset, limit int) ([]string, error) {
	return s.ids(ctx, `SELECT title FROM profile_titles
		WHERE profile_id = ? AND last_played_at > 0
			AND (title LIKE 'movie/%' OR title GLOB 'series/*/*/e*' OR title GLOB 'series/*/*/s*/e*' OR title LIKE 'item/%')
		ORDER BY last_played_at DESC, title LIMIT ? OFFSET ?`, profileID, limit, offset)
}

func (s *Store) ids(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, q, args...)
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

func marks(n int) string {
	if n <= 0 {
		return ""
	}
	return "?" + strings.Repeat(", ?", n-1)
}

// ForgetProgress forgets where a profile stopped in a title, which takes it
// out of Continue Watching; whether it watched it is kept.
func (s *Store) ForgetProgress(ctx context.Context, profileID, title string) error {
	title = s.CurrentKey(ctx, title)
	_, err := s.db.ExecContext(ctx, `UPDATE profile_titles SET position_ms = 0, updated_at = ?
		WHERE profile_id = ? AND title = ?`, time.Now().Unix(), profileID, title)
	return err
}

// ClearPersonal forgets everything kept about a profile's titles, the
// audio and subtitles it chose for each included (they'd still show what
// it watched).
func (s *Store) ClearPersonal(ctx context.Context, profileID string) error {
	// All or nothing: a clearing cut short isn't half done.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"continue_dismissed", "not_interested", "title_tracks", "profile_titles"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE profile_id = ?`, profileID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CopiedInto is the Overfin account a user of another Jellyfin server had
// their history copied into; "" if none.
func (s *Store) CopiedInto(ctx context.Context, serverID, userID string) (string, error) {
	var account string
	err := s.read.QueryRowContext(ctx, `SELECT account_id FROM history_copies WHERE server_id = ?1 AND user_id = ?2
		UNION ALL SELECT ?3 FROM history_copies_kept WHERE old_key = ?4 LIMIT 1`,
		serverID, userID, CopiedIntoDeleted, oldCopyKey(serverID, userID)).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return account, err
}

// CopiedIntoDeleted is CopiedInto's answer for an old account copied into
// an Overfin account deleted since: copied all the same.
const CopiedIntoDeleted = "deleted"

// oldCopyKey is what's kept of an old account copied into an Overfin
// account deleted since: a hash of its server's ID and its user ID.
func oldCopyKey(serverID, userID string) string {
	h := sha256.Sum256([]byte(serverID + "\x00" + userID))
	return hex.EncodeToString(h[:])
}

// keepCopies keeps the old accounts copied into an Overfin account about
// to be deleted (their hashed keys), so none is copied into another.
func keepCopies(ctx context.Context, tx *sql.Tx, accountID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT server_id, user_id FROM history_copies WHERE account_id = ?`, accountID)
	if err != nil {
		return err
	}
	var keys []string
	for rows.Next() {
		var server, user string
		if err := rows.Scan(&server, &user); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, oldCopyKey(server, user))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO history_copies_kept (old_key) VALUES (?)`, k); err != nil {
			return err
		}
	}
	return nil
}

// RecordCopy notes that a user of another Jellyfin server had their
// history copied into account.
func (s *Store) RecordCopy(ctx context.Context, serverID, userID, account string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := recordCopy(ctx, tx, serverID, userID, account); err != nil {
		return err
	}
	return tx.Commit()
}

func recordCopy(ctx context.Context, tx *sql.Tx, serverID, userID, account string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO history_copies (server_id, user_id, account_id, copied_at)
		VALUES (?, ?, ?, ?)`, serverID, userID, account, time.Now().Unix())
	return err
}

// AccountCopy is when a history from another server was copied into the
// account; ok is false if none was.
func (s *Store) AccountCopy(ctx context.Context, accountID string) (at time.Time, ok bool, err error) {
	var unix sql.NullInt64
	err = s.read.QueryRowContext(ctx, `SELECT max(copied_at) FROM history_copies WHERE account_id = ?`, accountID).Scan(&unix)
	if err != nil || !unix.Valid {
		return time.Time{}, false, err
	}
	return time.Unix(unix.Int64, 0), true, nil
}

// ForgetCopies forgets the histories copied into an account, so it may
// bring one again, and the accounts they came from may be copied again.
// What was copied stays.
func (s *Store) ForgetCopies(ctx context.Context, accountID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM history_copies WHERE account_id = ?`, accountID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
