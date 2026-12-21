package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// Titles' artwork, from TMDB, by title key.

// ArtworkTarget is a film or a series whose artwork is to be fetched, with
// the seasons the library has of it.
type ArtworkTarget struct {
	Kind    string // movie, series
	TMDB    string
	Seasons []int
}

// Key is the target's title key.
func (t ArtworkTarget) Key() string { return t.Kind + "/tmdb/" + t.TMDB }

// ArtworkToFetch returns up to limit films and series this server holds
// (its library's and its paired servers', heldTitles) whose artwork wasn't
// fetched since before.
func (s *Store) ArtworkToFetch(ctx context.Context, before time.Time, limit int) ([]ArtworkTarget, error) {
	// The seasons: the library's, and those paired servers hold.
	rows, err := s.read.QueryContext(ctx, `SELECT kind, tmdb, (SELECT group_concat(DISTINCT n) FROM (
				SELECT se.season_number AS n FROM catalog_items se JOIN catalog_items o ON o.id = se.series_id
				WHERE t.kind = 'series' AND se.kind = 'season' AND se.season_number IS NOT NULL
				AND o.kind = 'series' AND o.tmdb = t.tmdb
				UNION SELECT CAST(substr(p.title_key, length('series/tmdb/' || t.tmdb || '/s') + 1) AS INTEGER) FROM peer_titles p
				WHERE t.kind = 'series' AND p.kind = 'season' AND p.title_key LIKE 'series/tmdb/' || t.tmdb || '/s%'
				AND EXISTS (SELECT 1 FROM peers e WHERE e.id = p.peer_id AND e.state = 'paired' AND e.suspended_at IS NULL)))
		FROM (`+heldTitles+`) t
		WHERE NOT EXISTS (SELECT 1 FROM artwork_fetched f WHERE f.key = t.kind || '/tmdb/' || t.tmdb AND f.fetched_at >= ?)
		`+ownFirst+`
		LIMIT ?`, before.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArtworkTarget
	for rows.Next() {
		var t ArtworkTarget
		var seasons sql.NullString
		if err := rows.Scan(&t.Kind, &t.TMDB, &seasons); err != nil {
			return nil, err
		}
		for _, n := range splitList(seasons.String) {
			if v, err := strconv.Atoi(n); err == nil {
				t.Seasons = append(t.Seasons, v)
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func splitList(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	return out
}

// SetArtwork replaces a target's artwork, its seasons' and episodes'
// included: images maps title keys to their images by type ("poster",
// "backdrop", "logo", "still", "textless": a poster without text, kept
// even empty, which says TMDB has none).
func (s *Store) SetArtwork(ctx context.Context, t ArtworkTarget, images map[string]map[string]string, at time.Time) error {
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
	key := t.Key()
	if _, err := tx.ExecContext(ctx, `DELETE FROM artwork WHERE key = ? OR key LIKE ? ESCAPE '\'`,
		key, likePrefix(key+"/")); err != nil {
		return err
	}
	for k, byType := range images {
		if k != key && !hasPrefix(k, key+"/") {
			continue // only the target's own
		}
		for typ, path := range byType {
			if path == "" && typ != "textless" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO artwork (key, type, path) VALUES (?, ?, ?)
				ON CONFLICT (key, type) DO UPDATE SET path = excluded.path`, k, typ, path); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO artwork_fetched (key, fetched_at) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET fetched_at = excluded.fetched_at`, key, at.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

// keyRange is the range of the keys starting with p (not empty, and not
// ending in the highest byte), as lo <= key < hi: unlike LIKE, an index
// serves it.
func keyRange(p string) (lo, hi string) {
	return p, p[:len(p)-1] + string(p[len(p)-1]+1)
}

// likePrefix is a LIKE pattern for what starts with p.
func likePrefix(p string) string {
	out := make([]byte, 0, len(p)+1)
	for i := 0; i < len(p); i++ {
		if p[i] == '%' || p[i] == '_' || p[i] == '\\' {
			out = append(out, '\\')
		}
		out = append(out, p[i])
	}
	return string(append(out, '%'))
}

// Artwork returns the artwork of title keys: key → type → TMDB path.
func (s *Store) Artwork(ctx context.Context, keys []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	for start := 0; start < len(keys); start += 500 {
		chunk := keys[start:min(start+500, len(keys))]
		args := make([]any, len(chunk))
		for i, k := range chunk {
			args[i] = k
		}
		rows, err := s.read.QueryContext(ctx, `SELECT key, type, path FROM artwork WHERE key IN (`+marks(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k, typ, path string
			if err := rows.Scan(&k, &typ, &path); err != nil {
				rows.Close()
				return nil, err
			}
			if out[k] == nil {
				out[k] = map[string]string{}
			}
			out[k][typ] = path
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ArtworkItems lists library items (by item ID) the image at path
// (of type typ) belongs to: the titles with that key, and for a series'
// own image, its seasons and episodes too. At most limit. A text-free
// poster is a poster; one an admin chose (title_edits), the title's.
func (s *Store) ArtworkItems(ctx context.Context, typ, path string, limit int) ([]string, error) {
	return s.ids(ctx, `SELECT i.id FROM (
			SELECT key FROM artwork WHERE (type = ?1 OR (?1 = 'poster' AND type = 'textless')) AND path = ?2
			UNION SELECT kind || '/tmdb/' || tmdb FROM title_edits WHERE field = ?1 AND value = ?2) a
		JOIN catalog_items i ON i.title_key = a.key OR (i.title_key >= a.key || '/' AND i.title_key < a.key || '0')
		LIMIT ?3`, typ, path, limit)
}

// TextlessKnown says whether a title's text-free poster was asked of TMDB
// (an empty one is TMDB's none), and whether its artwork is kept at all.
func (s *Store) TextlessKnown(ctx context.Context, t ArtworkTarget) (known, kept bool, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM artwork WHERE key = ?1 AND type = 'textless'),
		EXISTS (SELECT 1 FROM artwork_fetched WHERE key = ?1)`, t.Key()).Scan(&known, &kept)
	return known, kept, err
}

// SetTextless keeps a title's text-free poster ("" when TMDB has none):
// only for a title whose artwork is kept.
func (s *Store) SetTextless(ctx context.Context, t ArtworkTarget, path string) error {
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
	_, err = tx.ExecContext(ctx, `INSERT INTO artwork (key, type, path)
		SELECT ?, 'textless', ? WHERE EXISTS (SELECT 1 FROM artwork_fetched WHERE key = ?)
		ON CONFLICT (key, type) DO UPDATE SET path = excluded.path`, t.Key(), path, t.Key())
	if err != nil {
		return err
	}
	return tx.Commit()
}

// refetchAge is how far back a fetch is dated to have it made again soon
// (as migration 171 does): older than catalog.TitlesFresh, so the next
// pass fetches it, younger than catalog.Kept, so its artwork stays
// meanwhile. Its row stays: deleted, PurgeArtwork would no longer find
// the artwork of a title not fetched again (one no longer held), kept
// past TMDB's six months.
const refetchAge = 121 * 24 * time.Hour

// PurgeArtwork deletes the artwork not fetched again since before.
func (s *Store) PurgeArtwork(ctx context.Context, before time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keys, err := tx.QueryContext(ctx, `SELECT key FROM artwork_fetched WHERE fetched_at < ?`, before.Unix())
	if err != nil {
		return err
	}
	var old []string
	for keys.Next() {
		var k string
		if err := keys.Scan(&k); err != nil {
			keys.Close()
			return err
		}
		old = append(old, k)
	}
	keys.Close()
	for _, k := range old {
		if _, err := tx.ExecContext(ctx, `DELETE FROM artwork WHERE key = ? OR key LIKE ? ESCAPE '\'`, k, likePrefix(k+"/")); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM artwork_fetched WHERE key = ?`, k); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TMDBLanguage is the language TMDB's data is asked in: the default
// language's tag ("fr-CA"), or, from before, its two letters.
func (s *Store) TMDBLanguage(ctx context.Context) (string, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'tmdb-language'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "en", nil
	}
	return string(v), err
}

// SetTMDBLanguage changes it. Artwork is fetched again in the new language,
// and so are titles' pages.
func (s *Store) SetTMDBLanguage(ctx context.Context, lang string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('tmdb-language', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, []byte(lang)); err != nil {
		return err
	}
	// Fetched again: a library title's data at the keeper's next pass,
	// another title's page the next time it's opened. Seasons keep their
	// time: an old one is deleted, not fetched again (PurgeSeasons), and
	// the library's come with their series anyway.
	if _, err := tx.ExecContext(ctx, `UPDATE artwork_fetched SET fetched_at = min(fetched_at, ?)`, s.now().Add(-refetchAge).Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE catalog_titles SET details_at = 0`); err != nil {
		return err
	}
	return tx.Commit()
}

// TitlesShown is which titles no library has are shown: "all", "released"
// (out somewhere, theatres included), "home" (can be watched at home), or
// "library" (none: no discovery, no wishlist, and searches find only the
// library's titles and people; paired servers' titles count as the
// library's); "released" until the panel says otherwise.
func (s *Store) TitlesShown(ctx context.Context) (string, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'titles-shown'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "released", nil
	}
	return string(v), err
}

// SetTitlesShown changes it.
func (s *Store) SetTitlesShown(ctx context.Context, shown string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('titles-shown', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, []byte(shown))
	return err
}

// TitleAvailability is whether a title's page says where it's
// available: this server, and the paired servers holding it; on until the
// panel says otherwise.
func (s *Store) TitleAvailability(ctx context.Context) (bool, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'title-availability'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return string(v) != "off", err
}

// SetTitleAvailability changes it.
func (s *Store) SetTitleAvailability(ctx context.Context, on bool) error {
	v := "off"
	if on {
		v = "on"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('title-availability', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, []byte(v))
	return err
}

// HomeMissing is whether the home page shows titles no library has, among
// what's trending and in its slideshow; off until the panel says otherwise.
func (s *Store) HomeMissing(ctx context.Context) (bool, error) {
	var v []byte
	err := s.read.QueryRowContext(ctx, `SELECT value FROM meta WHERE name = 'home-missing'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return string(v) == "on", err
}

// SetHomeMissing changes it.
func (s *Store) SetHomeMissing(ctx context.Context, on bool) error {
	v := "off"
	if on {
		v = "on"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (name, value) VALUES ('home-missing', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, []byte(v))
	return err
}
