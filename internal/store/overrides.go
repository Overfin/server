package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Titles an admin identified by hand (migration 147): the TMDB title a
// film or a series really is, over the one Jellyfin or Overfin's matching
// gave it. Overfin keeps the choice with the files, by their
// fingerprints, never with Jellyfin's item: the same file added again
// (a new item) keeps it, a file replaced by another is identified afresh.
// Jellyfin isn't told, and its scans can't undo it.

// fixesOf selects the hand fixes (id, tmdb, set_at) of the film or the
// series whose ID is the SQL expression item: those its files carry (a
// series', its episodes'), and the one waiting for its files to be read.
// Two (twin files fixed apart) go by the later.
func fixesOf(item string) string {
	return `SELECT f.id, f.tmdb, f.set_at FROM title_fixes f JOIN catalog_items fi ON fi.id = ` + item + ` AND fi.kind = f.kind
		WHERE f.item_id = fi.id OR f.id IN (SELECT ff.fix_id FROM title_fix_files ff
			JOIN catalog_copies c ON c.fingerprint = ff.fingerprint
			WHERE c.item_id = fi.id OR c.item_id IN (SELECT e.id FROM catalog_items e WHERE e.kind = 'episode' AND e.series_id = fi.id))`
}

// queryRower is a database, a connection or a transaction.
type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// fixOf is the hand fix of a film or a series (by item ID): its ID and
// TMDB ID; 0 and "" without one.
func fixOf(ctx context.Context, q queryRower, itemID string) (id int64, tmdb string, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, tmdb FROM (`+fixesOf("?")+`) ORDER BY set_at DESC, id DESC LIMIT 1`, itemID).
		Scan(&id, &tmdb)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return id, tmdb, err
}

// itemFiles selects the fingerprints of a film's or a series' files (a
// series', its episodes'), the item's ID given twice.
const itemFiles = `SELECT DISTINCT c.fingerprint FROM catalog_copies c
	WHERE c.item_id = ? OR c.item_id IN (SELECT e.id FROM catalog_items e WHERE e.kind = 'episode' AND e.series_id = ?)`

// dropFixes deletes the hand fixes of a film or a series, whichever files
// they reach.
func dropFixes(ctx context.Context, tx *sql.Tx, itemID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM title_fixes WHERE id IN (SELECT id FROM (`+fixesOf("?")+`))`, itemID)
	return err
}

// fixFiles gives a hand fix the fingerprints of its item's files read so
// far (a file another fix has keeps that one); with one, the fix no
// longer waits by the item.
func fixFiles(ctx context.Context, tx *sql.Tx, fix int64, itemID string) error {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO title_fix_files (fingerprint, fix_id) SELECT fingerprint, ? FROM (`+
		itemFiles+`)`, fix, itemID, itemID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE title_fixes SET item_id = NULL
		WHERE id = ? AND EXISTS (SELECT 1 FROM title_fix_files WHERE fix_id = ?)`, fix, fix)
	return err
}

// SetOverride makes a film or a series (by Jellyfin item ID) the TMDB
// title tmdb, kept with its files' fingerprints (waiting by the item
// while none is read). What profiles did with its files (watched, where
// they stopped, favourites, their tracks) moves to the title it really
// is, added up with what they did there already (moveKeys), unless
// another copy is still the old title: then it's that one's. What they
// asked of the old title (wishes, "not interested") stays with it.
// ErrNotFound when the item isn't a film or a series of the index.
func (s *Store) SetOverride(ctx context.Context, itemID, tmdb string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var kind string
	var oldKey sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT kind, title_key FROM catalog_items WHERE id = ? AND kind IN ('movie', 'series')`,
		itemID).Scan(&kind, &oldKey)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := dropFixes(ctx, tx, itemID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO title_fixes (kind, tmdb, set_at, item_id) VALUES (?, ?, ?, ?)`,
		kind, tmdb, at.Unix(), itemID)
	if err != nil {
		return err
	}
	fix, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err := fixFiles(ctx, tx, fix, itemID); err != nil {
		return err
	}
	if err := s.retitle(ctx, tx, itemID, kind, tmdb, oldKey.String); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.RefreshTitleKeys(ctx)
}

// fileTitle is the film or the series a version of item is a file of:
// the film itself, an episode's series; "" for none.
func fileTitle(ctx context.Context, tx *sql.Tx, itemID string) (string, error) {
	var title sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT CASE kind WHEN 'movie' THEN id WHEN 'episode' THEN series_id END
		FROM catalog_items WHERE id = ?`, itemID).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return title.String, err
}

// fixFollows keeps a film's or a series' hand fix with its files once the
// copy index read or lost one of them (had: whether it had a fix
// before): a fix waiting by the item goes to their fingerprints, a
// series' new episodes join its fix, and the item takes the fix's title
// (a file added again, under a new item). One that lost its fix, its
// files replaced by others, is matched again from its names. It says
// whether the item changed title.
func (s *Store) fixFollows(ctx context.Context, tx *sql.Tx, itemID string, had bool) (bool, error) {
	var kind string
	var tmdb, oldKey sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT kind, tmdb, title_key FROM catalog_items WHERE id = ? AND kind IN ('movie', 'series')`,
		itemID).Scan(&kind, &tmdb, &oldKey)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var waiting int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM title_fixes WHERE item_id = ?`, itemID).Scan(&waiting); err == nil {
		if err := fixFiles(ctx, tx, waiting, itemID); err != nil {
			return false, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	fix, fixed, err := fixOf(ctx, tx, itemID)
	if err != nil {
		return false, err
	}
	if fix != 0 && kind == "series" {
		if err := fixFiles(ctx, tx, fix, itemID); err != nil {
			return false, err
		}
	}
	switch {
	case fix != 0 && fixed != tmdb.String:
		return true, s.retitle(ctx, tx, itemID, kind, fixed, oldKey.String)
	case fix == 0 && had:
		var files int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (`+itemFiles+`)`, itemID, itemID).Scan(&files); err != nil || files == 0 {
			return false, err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM title_matches WHERE item_id = ?`, itemID)
		return false, err
	}
	return false, nil
}

// ClearOverride gives a film or a series back the TMDB title Jellyfin
// gave it, to check (Identification), its files' fix forgotten; what
// profiles did with it moves back the same way.
func (s *Store) ClearOverride(ctx context.Context, itemID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var kind string
	var oldKey, jellyfinTMDB sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT kind, title_key, jellyfin_tmdb FROM catalog_items
		WHERE id = ? AND kind IN ('movie', 'series')`, itemID).Scan(&kind, &oldKey, &jellyfinTMDB)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := dropFixes(ctx, tx, itemID); err != nil {
		return err
	}
	// The item goes back to Jellyfin's title, to check: Jellyfin's ID is
	// often the very title the admin fixed, so it's never taken as sure.
	// Overfin's match says that title from now on (kept as it was, the
	// next pass would put the item back on it, foundTMDB reading matches
	// before Jellyfin's, leaving what profiles did on a title no item
	// would be), with the doubts and candidates it had, else one saying
	// the fix was undone; for the same names, it isn't matched again.
	undone, err := json.Marshal([]MatchReason{{Code: "undone",
		Text: "The title chosen by hand was undone: check which title this is."}})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO title_matches (item_id, tmdb, sure, reasons, candidates, folder_name,
			file_name, source, matched_at)
		SELECT id, jellyfin_tmdb, 0, ?, '[]', folder_name, file_name, 'overfin', ? FROM catalog_items WHERE id = ?
		ON CONFLICT (item_id) DO UPDATE SET tmdb = excluded.tmdb, sure = 0, source = 'overfin',
			reasons = CASE WHEN title_matches.reasons IN ('', '[]') THEN excluded.reasons ELSE title_matches.reasons END`,
		string(undone), s.now().Unix(), itemID); err != nil {
		return err
	}
	if err := s.retitle(ctx, tx, itemID, kind, jellyfinTMDB.String, oldKey.String); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.RefreshTitleKeys(ctx)
}

// retitle sets an item's TMDB ID ("" for none) and moves what profiles did
// with its old title (oldKey, and its seasons and episodes) to the new
// one, unless another film or series is still the old title.
func (s *Store) retitle(ctx context.Context, tx *sql.Tx, itemID, kind, tmdb, oldKey string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE catalog_items SET tmdb = ? WHERE id = ?`, nullString(tmdb), itemID); err != nil {
		return err
	}
	if tmdb == "" || oldKey == "" {
		return nil
	}
	newKey := kind + "/tmdb/" + tmdb
	if newKey == oldKey {
		return nil
	}
	var shared bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_items WHERE title_key = ? AND id != ?
		AND kind IN ('movie', 'series'))`, oldKey, itemID).Scan(&shared); err != nil || shared {
		return err
	}
	// The new title's episodes have other IDs: what profiles did stays with
	// the files, by their numbers, until the new title's are known.
	if old, ok := strings.CutPrefix(oldKey, "series/tmdb/"); ok {
		if err := marksToNumbers(ctx, tx, old); err != nil {
			return err
		}
	}
	if err := moveKeys(ctx, tx, oldKey, newKey); err != nil {
		return err
	}
	if kind == "series" {
		return marksToIDs(ctx, tx, tmdb, -1)
	}
	return nil
}

// Overrides returns the TMDB IDs admins chose for the index's films and
// series, by item ID.
func (s *Store) Overrides(ctx context.Context) (map[string]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT i.id, (SELECT tmdb FROM (`+fixesOf("i.id")+`) ORDER BY set_at DESC, id DESC LIMIT 1)
		FROM catalog_items i WHERE i.kind IN ('movie', 'series')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id string
		var tmdb sql.NullString
		if err := rows.Scan(&id, &tmdb); err != nil {
			return nil, err
		}
		if tmdb.Valid {
			out[id] = tmdb.String
		}
	}
	return out, rows.Err()
}
