package store

import (
	"context"
	"database/sql"
	"time"
)

// Titles the library knows only by an IMDb or a TVDB ID, found on TMDB
// (migration 023).

// FindTarget is a film or a series to look for on TMDB by another ID.
type FindTarget struct {
	Kind     string // movie, series
	Source   string // imdb, tvdb
	External string
}

// TitlesToFind lists up to limit films and series without a TMDB ID that
// have an IMDb (else TVDB) ID not looked for since before.
func (s *Store) TitlesToFind(ctx context.Context, before time.Time, limit int) ([]FindTarget, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT DISTINCT i.kind, CASE WHEN i.imdb IS NOT NULL THEN 'imdb' ELSE 'tvdb' END,
			coalesce(i.imdb, i.tvdb)
		FROM catalog_items i
		WHERE i.kind IN ('movie', 'series') AND i.tmdb IS NULL AND (i.imdb IS NOT NULL OR i.tvdb IS NOT NULL)
		AND NOT EXISTS (SELECT 1 FROM tmdb_found f WHERE f.kind = i.kind
			AND f.source = CASE WHEN i.imdb IS NOT NULL THEN 'imdb' ELSE 'tvdb' END
			AND f.external = coalesce(i.imdb, i.tvdb) AND f.fetched_at >= ?)
		LIMIT ?`, before.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FindTarget
	for rows.Next() {
		var t FindTarget
		if err := rows.Scan(&t.Kind, &t.Source, &t.External); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetFound records what TMDB said a film's or a series' other ID names
// (tmdb "": nothing). Found, the index's items get the TMDB ID, and what
// profiles did with the title moves to its new key.
func (s *Store) SetFound(ctx context.Context, t FindTarget, tmdb string, at time.Time) error {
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
	if _, err := tx.ExecContext(ctx, `INSERT INTO tmdb_found (kind, source, external, tmdb, fetched_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (kind, source, external) DO UPDATE SET tmdb = excluded.tmdb, fetched_at = excluded.fetched_at`,
		t.Kind, t.Source, t.External, nullString(tmdb), at.Unix()); err != nil {
		return err
	}
	if tmdb != "" {
		column := map[string]string{"imdb": "imdb", "tvdb": "tvdb"}[t.Source]
		if _, err := tx.ExecContext(ctx, `UPDATE catalog_items SET tmdb = ? WHERE kind = ? AND tmdb IS NULL AND `+column+` = ?`,
			tmdb, t.Kind, t.External); err != nil {
			return err
		}
		// The title's key, and its seasons' and episodes', change with it:
		// what profiles did adds up with what they did under the new key
		// already (moveKeys), and a series' episodes, by their numbers
		// here, take TMDB's IDs where they're known, as a correction's do
		// (retitle).
		old, now := t.Kind+"/"+t.Source+"/"+t.External, t.Kind+"/tmdb/"+tmdb
		if err := moveKeys(ctx, tx, old, now); err != nil {
			return err
		}
		if t.Kind == "series" {
			if err := marksToIDs(ctx, tx, tmdb, -1); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.RefreshTitleKeys(ctx)
}

// foundTMDB is the TMDB ID an item is known by: the one an admin chose
// (fixOfNew, by its files and those of members, the items of the same
// write it holds), else the one Overfin matched it to (title_matches),
// else the index's (CatalogItem.TMDB), else the one found for its other
// IDs; "" when there's none.
func (s *Store) foundTMDB(ctx context.Context, q queryRower, it CatalogItem, members []string) string {
	if it.Kind != "movie" && it.Kind != "series" {
		return it.TMDB
	}
	if fix, fixed, _ := fixOfNew(ctx, q, it.ID, it.Kind, members); fix != 0 {
		return fixed
	}
	var tmdb sql.NullString
	if q.QueryRowContext(ctx, `SELECT tmdb FROM title_matches WHERE item_id = ?`, it.ID).Scan(&tmdb); tmdb.Valid {
		return tmdb.String
	}
	if it.TMDB != "" {
		return it.TMDB
	}
	q.QueryRowContext(ctx, `SELECT tmdb FROM tmdb_found WHERE kind = ? AND tmdb IS NOT NULL
		AND ((source = 'imdb' AND external = ?) OR (source = 'tvdb' AND external = ?)) LIMIT 1`,
		it.Kind, it.IMDb, it.TVDB).Scan(&tmdb)
	return tmdb.String
}
