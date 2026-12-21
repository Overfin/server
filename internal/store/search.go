package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode/utf8"
)

// Search (POST /search).

// FillSearchNames gives the titles kept before searching existed their
// search name, once.
func (s *Store) FillSearchNames(ctx context.Context) error {
	rows, err := s.read.QueryContext(ctx, `SELECT kind, tmdb, name FROM catalog_titles WHERE search_name IS NULL`)
	if err != nil {
		return err
	}
	type row struct{ kind, tmdb, name string }
	var todo []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.kind, &r.tmdb, &r.name); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(todo) == 0 {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range todo {
		if _, err := tx.ExecContext(ctx, `UPDATE catalog_titles SET search_name = ? WHERE kind = ? AND tmdb = ?`,
			Fold(r.name), r.kind, r.tmdb); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// likeWords is a LIKE pattern for a folded query: its words, in order,
// anything between them.
func likeWords(query string) string {
	var b strings.Builder
	b.WriteByte('%')
	for _, w := range strings.Fields(query) {
		b.WriteString(strings.TrimSuffix(likePrefix(w), "%"))
		b.WriteByte('%')
	}
	return b.String()
}

// matchWords is a full-text query for search_names (migration 165) of a
// folded query's words of three letters or more, each a phrase: the names
// holding all of them. "" when it has none (the index has only runs of
// three).
func matchWords(query string) string {
	var phrases []string
	for _, w := range strings.Fields(query) {
		if utf8.RuneCountInString(w) >= 3 {
			phrases = append(phrases, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
		}
	}
	return strings.Join(phrases, " AND ")
}

// searchIndexShare: a search reads the names the index finds while they
// are fewer than this share of all (1/3); more, it reads them all.
var searchIndexShare = 3

// SearchLibrary finds the library's films and series, and those paired
// servers hold for us (ROADMAP.md milestone 6), by title key, whose
// name matches query: TMDB's name, or a file's own for one TMDB doesn't
// know, or a name an admin gave it, in any language. Whole names first,
// then names that start so, then the others, the best rated first. At
// most limit.
func (s *Store) SearchLibrary(ctx context.Context, query string, limit int, trustedOnly bool) ([]string, error) {
	q := Fold(query)
	if q == "" {
		return nil, nil
	}
	pattern, prefix := likeWords(q), strings.TrimSuffix(likePrefix(q), "%")+"%"
	name := `coalesce(t.search_name, i.name)`
	rank := func(name string) string {
		return `CASE WHEN ` + name + ` = ?1 THEN 0 WHEN ` + name + ` LIKE ?2 ESCAPE '\' THEN 1 WHEN ` + name + ` LIKE ?3 ESCAPE '\' THEN 2 ELSE 3 END`
	}
	edited := `(SELECT min(` + rank("e.folded") + `) FROM title_edits e
		WHERE e.kind = i.kind AND e.tmdb = i.tmdb AND e.field = 'name')`
	// Only the titles whose names the index of names finds: those holding
	// every word of three letters or more, through its runs of three, or
	// for a query of shorter words only, those it matches, read name by
	// name (the index's names alone, which costs a fraction of reading
	// every title). Any name the query matches is among them. When a third
	// of the names or more are (reading every title then costs less), all.
	// Their number is told by the highest row of the index, which may be
	// more after names gone. The names found are read once, and handed to
	// the query by their rows.
	filter, filterArg := `search_names MATCH ?`, any(matchWords(q))
	if filterArg == "" {
		filter, filterArg = `name LIKE ? ESCAPE '\'`, pattern
	}
	var names int
	if err := s.read.QueryRowContext(ctx, `SELECT coalesce(max(rid), 0) FROM search_keys`).Scan(&names); err != nil {
		return nil, err
	}
	rids, err := s.ids(ctx, `SELECT rowid FROM search_names WHERE `+filter+` LIMIT ?`, filterArg, names/searchIndexShare+1)
	if err != nil {
		return nil, err
	}
	indexed := len(rids) <= names/searchIndexShare
	items := `SELECT kind, tmdb, title_key, coalesce(search_own, lower(name)) AS name, community_rating FROM catalog_items`
	hits, local, peer := "", items, ""
	args := []any{q, prefix, pattern, limit}
	if indexed {
		// An item found both by its own name and its TMDB page comes twice:
		// a title's best rank and rating are the same.
		hits = `WITH hits AS MATERIALIZED (SELECT k.kind, k.tmdb, k.item FROM search_keys k
			WHERE k.rid IN (SELECT value FROM json_each(?5))) `
		local = items + ` WHERE id IN (SELECT item FROM hits WHERE item IS NOT NULL)
			UNION ALL ` + items + ` WHERE (kind, tmdb) IN (SELECT kind, tmdb FROM hits WHERE tmdb IS NOT NULL)`
		peer = ` AND x.title_key IN (SELECT kind || '/tmdb/' || tmdb FROM hits WHERE tmdb IS NOT NULL)`
		args = append(args, "["+strings.Join(rids, ",")+"]")
	}
	// TMDB's names and ratings from their index (see fromTMDB).
	return s.ids(ctx, hits+`SELECT title_key FROM (
			SELECT title_key, min(rank) AS rank, max(rating) AS rating FROM (
				SELECT i.title_key, min(`+rank(name)+`, coalesce(`+edited+`, 3)) AS rank,
					coalesce(t.rating, i.community_rating, 0) AS rating
				FROM (`+local+`
					UNION ALL SELECT x.kind, substr(x.title_key, length(x.kind) + 7), x.title_key, '', NULL FROM peer_titles x
					JOIN peers p ON p.id = x.peer_id AND `+readPeer(trustedOnly)+`
					WHERE +x.kind IN ('movie', 'series') AND x.title_key LIKE x.kind || '/tmdb/%'`+peer+`) i
				LEFT JOIN catalog_titles t INDEXED BY catalog_titles_listing ON t.kind = i.kind AND t.tmdb = i.tmdb
				WHERE +i.kind IN ('movie', 'series') AND +i.title_key IS NOT NULL)
			WHERE rank < 3 GROUP BY title_key)
		ORDER BY rank, rating DESC, title_key LIMIT ?4`, args...)
}

// PersonHit is a person a search found.
type PersonHit struct {
	TMDB, Name, Profile, Department string
}

// PutPeopleHits keeps the people a search found, so their photos can be
// shown, without their pages (fetched when opened); those kept already
// stay as they are.
func (s *Store) PutPeopleHits(ctx context.Context, people []PersonHit, at time.Time) error {
	done, ok := s.tmdbWrite(ctx)
	if !ok {
		return nil // TMDB's token was removed since this was fetched
	}
	defer done()
	for _, p := range people {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO tmdb_people (id, name, biography, birthplace, department, profile,
				credits, fetched_at) VALUES (?, ?, '', '', ?, ?, '[]', ?) ON CONFLICT (id) DO NOTHING`,
			p.TMDB, p.Name, p.Department, nullString(p.Profile), at.Unix()); err != nil {
			return err
		}
	}
	return nil
}

// foldOwnNames fills migration 172's search_own: the films' and series'
// own names folded as queries are, which its trigger indexes again.
func foldOwnNames(ctx context.Context, tx *sql.Tx, _ *Store) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM catalog_items WHERE kind IN ('movie', 'series')`)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		names[id] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, name := range names {
		if _, err := tx.ExecContext(ctx, `UPDATE catalog_items SET search_own = ? WHERE id = ?`, Fold(name), id); err != nil {
			return err
		}
	}
	return nil
}
