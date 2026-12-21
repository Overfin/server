package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Title is a title from TMDB, as the catalog keeps it.
type Title struct {
	Kind     string // movie, series
	TMDB     string
	Name     string
	Year     int
	Overview string
	Poster   string // TMDB image paths, checked by the caller
	Backdrop string
	// Details is the title's page (genres, cast, seasons) as JSON; empty
	// until someone opens it.
	Details   []byte
	SeenAt    time.Time
	DetailsAt time.Time // zero without details
	// ItemID is the library item, when the index has the title; empty
	// otherwise.
	ItemID string
	// ReleaseDate (YYYY-MM-DD), Rating (TMDB's users', 0 to 10, from Votes
	// of them) and Popularity (TMDB's) come with a title's page; "" and 0
	// until then.
	ReleaseDate string
	Rating      float64
	Votes       int
	Popularity  float64
	// IMDb, TVDB and Wikidata are the other IDs TMDB gives it, with its
	// page; "" until then, or when TMDB gives none.
	IMDb, TVDB, Wikidata string
	// Genres are TMDB's, by ID, with their names in TMDB's language; they
	// come with a title's page.
	Genres []TitleGenre
	// Collection is the collection a film belongs to (TMDB's ID), 0 for
	// none; it comes with a film's page.
	Collection int
	// Keywords are TMDB's, with a title's page.
	Keywords []string
	// ListGenres are TMDB's genres by number, as its lists carry them:
	// kept when there are some (GenresLeftOut).
	ListGenres []int
	// ListLanguage (ISO 639-1) and ListVotes are its original language and
	// TMDB vote count as lists carry them: kept when given ("" and 0 leave
	// what's known), for Crossing.
	ListLanguage string
	ListVotes    int
}

// TitleGenre is one of TMDB's genres.
type TitleGenre struct {
	ID   int
	Name string
}

// PutTitles adds or refreshes titles seen at at, keeping their details.
func (s *Store) PutTitles(ctx context.Context, titles []Title, at time.Time) error {
	done, ok := s.tmdbWrite(ctx)
	if !ok {
		return nil // TMDB's token was removed since this was fetched
	}
	defer done()
	return s.putTitles(ctx, titles, at)
}

// putTitles is PutTitles for the writes of TMDB's data that already hold
// tmdbWrite.
func (s *Store) putTitles(ctx context.Context, titles []Title, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO catalog_titles
		(kind, tmdb, name, year, overview, poster, backdrop, seen_at, sort_name, search_name, list_language, list_votes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (kind, tmdb) DO UPDATE SET name = excluded.name, year = excluded.year,
			overview = excluded.overview, poster = excluded.poster, backdrop = excluded.backdrop,
			seen_at = excluded.seen_at, sort_name = excluded.sort_name,
			search_name = excluded.search_name,
			list_language = coalesce(excluded.list_language, list_language),
			list_votes = coalesce(excluded.list_votes, list_votes)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, t := range titles {
		if _, err := stmt.ExecContext(ctx, t.Kind, t.TMDB, t.Name, nullInt(t.Year), t.Overview,
			nullString(t.Poster), nullString(t.Backdrop), at.Unix(), SortName(t.Name), Fold(t.Name),
			nullString(t.ListLanguage), nullInt(t.ListVotes)); err != nil {
			return err
		}
		if len(t.ListGenres) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_list_genres WHERE kind = ? AND tmdb = ?`, t.Kind, t.TMDB); err != nil {
			return err
		}
		for _, g := range t.ListGenres {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO catalog_list_genres (kind, tmdb, genre) VALUES (?, ?, ?)`,
				t.Kind, t.TMDB, g); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// SetTitleDetails stores a title's page, fetched at at; the title itself
// is refreshed with it.
func (s *Store) SetTitleDetails(ctx context.Context, t Title, details []byte, at time.Time) error {
	done, ok := s.tmdbWrite(ctx)
	if !ok {
		return nil // TMDB's token was removed since this was fetched
	}
	defer done()
	if err := s.putTitles(ctx, []Title{t}, at); err != nil {
		return err
	}
	var rating, votes, popularity any
	if t.Rating > 0 {
		rating, votes = t.Rating, t.Votes
	}
	if t.Popularity > 0 {
		popularity = t.Popularity
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE catalog_titles SET details = ?, details_at = ?, release_date = ?, rating = ?,
		rating_votes = ?, popularity = ?, collection = ?, imdb = ?, tvdb = ?, wikidata = ? WHERE kind = ? AND tmdb = ?`, string(details), at.Unix(), nullString(t.ReleaseDate),
		rating, votes, popularity, nullInt(t.Collection), nullString(t.IMDb), nullString(t.TVDB), nullString(t.Wikidata), t.Kind, t.TMDB); err != nil {
		return err
	}
	// Its collection is known now: none to find.
	if _, err := tx.ExecContext(ctx, `DELETE FROM collections_to_find WHERE tmdb = ? AND ? = 'movie'`, t.TMDB, t.Kind); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_title_genres WHERE kind = ? AND tmdb = ?`, t.Kind, t.TMDB); err != nil {
		return err
	}
	for _, g := range t.Genres {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO catalog_title_genres (kind, tmdb, genre, name) VALUES (?, ?, ?, ?)`,
			t.Kind, t.TMDB, g.ID, g.Name); err != nil {
			return err
		}
	}
	if err := genreNamesFromTexts(ctx, tx, t); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_title_keywords WHERE kind = ? AND tmdb = ?`, t.Kind, t.TMDB); err != nil {
		return err
	}
	for _, k := range t.Keywords {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO catalog_title_keywords (kind, tmdb, keyword, folded) VALUES (?, ?, ?, ?)`,
			t.Kind, t.TMDB, k, FoldTag(k)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// genreNamesFromTexts names t's genres in the other languages its texts
// were kept in: TMDB lists a title's genres in the same order in every
// language, so the names in a text's details match t.Genres one by one.
func genreNamesFromTexts(ctx context.Context, tx *sql.Tx, t Title) error {
	if len(t.Genres) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT language, details, fetched_at FROM catalog_title_texts WHERE kind = ? AND tmdb = ?`,
		t.Kind, t.TMDB)
	if err != nil {
		return err
	}
	type named struct {
		language string
		names    []string
		at       int64
	}
	var found []named
	for rows.Next() {
		var n named
		var details string
		if err := rows.Scan(&n.language, &details, &n.at); err != nil {
			rows.Close()
			return err
		}
		var d struct{ Genres []string }
		if json.Unmarshal([]byte(details), &d) == nil && len(d.Genres) == len(t.Genres) {
			n.names = d.Genres
			found = append(found, n)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range found {
		for i, g := range t.Genres {
			if _, err := tx.ExecContext(ctx, `INSERT INTO tmdb_genre_names (genre, language, name, fetched_at) VALUES (?, ?, ?, ?)
				ON CONFLICT (genre, language) DO NOTHING`, g.ID, n.language, n.names[i], n.at); err != nil {
				return err
			}
		}
	}
	return nil
}

const titleColumns = `t.kind, t.tmdb, t.name, coalesce(t.year, 0), t.overview, coalesce(t.poster, ''),
	coalesce(t.backdrop, ''), t.details, t.seen_at, coalesce(t.details_at, 0),
	coalesce((SELECT i.id FROM catalog_items i WHERE i.kind = t.kind AND i.tmdb = t.tmdb ORDER BY i.id LIMIT 1), ''),
	coalesce(t.rating, 0), coalesce(t.rating_votes, 0)`

func scanTitle(row interface{ Scan(...any) error }) (*Title, error) {
	var t Title
	var seen, details int64
	if err := row.Scan(&t.Kind, &t.TMDB, &t.Name, &t.Year, &t.Overview, &t.Poster, &t.Backdrop,
		&t.Details, &seen, &details, &t.ItemID, &t.Rating, &t.Votes); err != nil {
		return nil, err
	}
	t.SeenAt = time.Unix(seen, 0)
	if details > 0 {
		t.DetailsAt = time.Unix(details, 0)
	}
	return &t, nil
}

// TitleByTMDB returns a title, or nil when the catalog doesn't have it.
func (s *Store) TitleByTMDB(ctx context.Context, kind, tmdb string) (*Title, error) {
	t, err := scanTitle(s.read.QueryRowContext(ctx, `SELECT `+titleColumns+` FROM catalog_titles t
		WHERE t.kind = ? AND t.tmdb = ?`, kind, tmdb))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// SetList replaces a discovery list with these TMDB IDs, in order.
func (s *Store) SetList(ctx context.Context, list, kind string, tmdbIDs []string) error {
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
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_lists WHERE list = ? AND kind = ?`, list, kind); err != nil {
		return err
	}
	for i, id := range tmdbIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_lists (list, kind, position, tmdb) VALUES (?, ?, ?, ?)`,
			list, kind, i, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Crossing is tmdbIDs, in order, without the titles in a language none of
// languages (ISO 639-1) is that have fewer than minVotes TMDB votes: what
// crossed borders stays, what's popular only where its language is spoken
// doesn't. A title whose language isn't known stays. The language is the
// one lists carry, else its page's; the votes, the most either says.
func (s *Store) Crossing(ctx context.Context, kind string, tmdbIDs, languages []string, minVotes int) ([]string, error) {
	if len(tmdbIDs) == 0 {
		return tmdbIDs, nil
	}
	spoken := map[string]bool{}
	for _, l := range languages {
		spoken[l] = true
	}
	ids, err := json.Marshal(tmdbIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT t.tmdb, coalesce(t.list_language, d.language, ''),
			max(coalesce(t.list_votes, 0), coalesce(t.rating_votes, 0))
		FROM json_each(?) j
		JOIN catalog_titles t ON t.kind = ? AND t.tmdb = j.value
		LEFT JOIN catalog_details_language d ON d.kind = t.kind AND d.tmdb = t.tmdb`, string(ids), kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id, language string
		var votes int
		if err := rows.Scan(&id, &language, &votes); err != nil {
			return nil, err
		}
		if language != "" && !spoken[language] && votes < minVotes {
			out[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	kept := make([]string, 0, len(tmdbIDs))
	for _, id := range tmdbIDs {
		if !out[id] {
			kept = append(kept, id)
		}
	}
	return kept, nil
}

// heldTitle is true for a list's title (t) that a library here has, or
// that a paired server holds for us (ROADMAP.md milestone 6), as a
// title's page counts them (TitleInfo's Items, Peers and Have): its own
// entry, by its TMDB ID or its key (a file matched by another ID, or by
// Overfin), or any of a series' seasons and episodes (keys under
// "series/tmdb/1399/": from it to "series/tmdb/1399" + "0"). With
// trustedOnly, only trusted servers' count (readPeer).
func heldTitle(trustedOnly bool) string {
	return `(EXISTS (SELECT 1 FROM catalog_items i WHERE i.kind = t.kind AND i.tmdb = t.tmdb)
	OR EXISTS (SELECT 1 FROM catalog_items i WHERE i.title_key = t.kind || '/tmdb/' || t.tmdb
		OR (i.title_key >= t.kind || '/tmdb/' || t.tmdb || '/' AND i.title_key < t.kind || '/tmdb/' || t.tmdb || '0'))
	OR EXISTS (SELECT 1 FROM peer_titles pt JOIN peers p ON p.id = pt.peer_id AND ` + readPeer(trustedOnly) + `
		WHERE pt.title_key = t.kind || '/tmdb/' || t.tmdb
			OR (pt.title_key >= t.kind || '/tmdb/' || t.tmdb || '/' AND pt.title_key < t.kind || '/tmdb/' || t.tmdb || '0')))`
}

// ListTitles returns a page of a discovery list, in order, from offset:
// all its titles, those available ("library": a library here or a paired
// server has them) or those that aren't yet ("missing"); with a ceiling,
// only those it allows, and paired servers' only when trusted
// (Access.TrustedOnly).
func (s *Store) ListTitles(ctx context.Context, list, kind, availability string, ceiling *Ceiling, offset, limit int) ([]Title, error) {
	filter := ""
	switch availability {
	case "library":
		filter = ` AND ` + heldTitle(ceiling != nil)
	case "missing":
		filter = ` AND NOT ` + heldTitle(ceiling != nil)
	}
	args := []any{list, kind}
	if ceiling != nil {
		cond, a := ceiling.allowed("t.kind", "t.tmdb")
		filter += ` AND ` + cond
		args = append(args, a...)
	}
	rows, err := s.read.QueryContext(ctx, `SELECT `+titleColumns+` FROM catalog_lists l
		JOIN catalog_titles t ON t.kind = l.kind AND t.tmdb = l.tmdb
		WHERE l.list = ? AND l.kind = ?`+filter+` ORDER BY l.position LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Title
	for rows.Next() {
		t, err := scanTitle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// PurgeTitles deletes the titles not fetched again since before: TMDB's
// terms allow keeping its data six months at most. Lists drop them too.
func (s *Store) PurgeTitles(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM catalog_titles WHERE seen_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM catalog_lists WHERE NOT EXISTS
		(SELECT 1 FROM catalog_titles t WHERE t.kind = catalog_lists.kind AND t.tmdb = catalog_lists.tmdb)`); err != nil {
		return 0, err
	}
	// Texts in other languages, and IDs found from IMDb's or TVDB's, as
	// long as the rest; a series' seasons and episodes go with its texts.
	for _, q := range []string{
		`DELETE FROM catalog_title_texts WHERE fetched_at < ?`,
		`DELETE FROM tmdb_found WHERE fetched_at < ?`,
		`DELETE FROM tmdb_genre_names WHERE fetched_at < ?`,
	} {
		if _, err := s.db.ExecContext(ctx, q, before.Unix()); err != nil {
			return 0, err
		}
	}
	for _, table := range []string{"catalog_season_texts", "catalog_episode_texts"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE NOT EXISTS (SELECT 1 FROM catalog_title_texts t
			WHERE t.kind = 'series' AND t.tmdb = `+table+`.series AND t.language = `+table+`.language)`); err != nil {
			return 0, err
		}
	}
	return res.RowsAffected()
}

// ForgetTMDB deletes every title, list, certification, text and
// collection: Overfin no longer uses TMDB's data, and its terms ask for it
// to be deleted then. IDs alone stay: own_episodes, which what profiles
// watched of episodes is keyed by, and episode_imdb.
func (s *Store) ForgetTMDB(ctx context.Context) error {
	// Writes of TMDB's data under way finish first; those that started
	// before, from then on, write nothing (tmdbstamp.go).
	s.tmdbMu.Lock()
	defer s.tmdbMu.Unlock()
	s.tmdbForgets++
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM catalog_lists`, `DELETE FROM catalog_titles`,
		`DELETE FROM rating_scales`, `DELETE FROM title_ratings`, `DELETE FROM title_ratings_fetched`, `DELETE FROM title_ages`,
		`DELETE FROM artwork`, `DELETE FROM artwork_fetched`, `DELETE FROM catalog_episodes`, `DELETE FROM catalog_seasons`, `DELETE FROM own_specials`, `DELETE FROM tmdb_people`,
		`DELETE FROM catalog_title_texts`, `DELETE FROM catalog_season_texts`, `DELETE FROM catalog_episode_texts`, `DELETE FROM tmdb_found`,
		`DELETE FROM tmdb_genre_names`, `DELETE FROM collections`, `DELETE FROM collections_to_find`,
		// The gateway forgets the image access answers it keeps (migration
		// 107): TMDB's images, refused now, are no longer served from its
		// cache.
		`INSERT INTO access_changes (at) VALUES (unixepoch())`,
		`DELETE FROM access_changes WHERE seq < (SELECT max(seq) FROM access_changes)`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
