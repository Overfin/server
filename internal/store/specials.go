package store

import (
	"context"
	"database/sql"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Specials told by their titles. A file is the episode its numbers are in
// TMDB's own order (RefreshTitleKeys), but specials are numbered otherwise
// by the apps that name files (Sonarr goes by TheTVDB): Prison Break's
// "The Old Ball and Chain (1) + Free (2)" is S00E01-E02 in its file and
// S00E08-E09 on TMDB. So a specials file whose name gives the titles of
// TMDB specials other than the ones its numbers say goes to those, in the
// order its name gives them, one for each of its episodes (a file of
// several has a row for each: range_of). A file whose numbers' specials
// are named in it, or whose name names none, or not as many as it holds,
// stays as its numbers say.

// specialFile is a specials file of a series: its rows (the item, then its
// range rows), by episode number.
type specialFile struct {
	series string
	name   string
	rows   []specialRow
}

type specialRow struct {
	id     string
	number int
}

// matchSpecials works out the keys of the specials files their titles
// name otherwise, into special_keys (RefreshTitleKeys reads them).
func (s *Store) matchSpecials(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, coalesce(c.range_of, c.id), coalesce(c.episode_number, -1), f.file_name, sr.tmdb
		FROM catalog_items c
		JOIN catalog_items f ON f.id = coalesce(c.range_of, c.id)
		JOIN catalog_items sr ON sr.id = c.series_id AND sr.kind = 'series'
		WHERE c.kind = 'episode' AND c.season_number = 0 AND f.file_name IS NOT NULL AND sr.tmdb IS NOT NULL
		ORDER BY 2, 3`)
	if err != nil {
		return err
	}
	files := map[string]*specialFile{}
	var order []string
	for rows.Next() {
		var id, file, name, series string
		var number int
		if err := rows.Scan(&id, &file, &number, &name, &series); err != nil {
			rows.Close()
			return err
		}
		f := files[file]
		if f == nil {
			f = &specialFile{series: series, name: name}
			files[file] = f
			order = append(order, file)
		}
		f.rows = append(f.rows, specialRow{id: id, number: number})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	keys := map[string]string{}
	specials := map[string][]tmdbSpecial{}
	for _, file := range order {
		f := files[file]
		list, ok := specials[f.series]
		if !ok {
			if list, err = s.tmdbSpecials(ctx, f.series); err != nil {
				return err
			}
			specials[f.series] = list
		}
		for id, key := range specialKeys(f, list) {
			keys[id] = key
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM special_keys`); err != nil {
		return err
	}
	for id, key := range keys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO special_keys (item_id, title_key) VALUES (?, ?)`, id, key); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// tmdbSpecial is one of TMDB's specials of a series, with its names.
type tmdbSpecial struct {
	id     int
	number int
	names  []string
}

// tmdbSpecials are a series' specials as TMDB's own order numbers them
// (own_specials), which files are named by. Without them (kept before
// they were), the season shown's, unless an order was chosen: that one
// numbers them otherwise, or has none, and the files stay as their
// numbers say until TMDB's own are fetched.
func (s *Store) tmdbSpecials(ctx context.Context, series string) ([]tmdbSpecial, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT tmdb_id, episode, name, coalesce(name_en, '') FROM own_specials
		WHERE series = ?1 ORDER BY episode`, series)
	if err != nil {
		return nil, err
	}
	out, err := scanSpecials(rows)
	if err != nil || len(out) > 0 {
		return out, err
	}
	rows, err = s.read.QueryContext(ctx, `SELECT tmdb_id, episode, name, coalesce(name_en, '') FROM catalog_episodes
		WHERE series = ?1 AND season = 0 AND tmdb_id IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM series_orders WHERE series = ?1) ORDER BY episode`, series)
	if err != nil {
		return nil, err
	}
	return scanSpecials(rows)
}

// scanSpecials reads specials (TMDB ID, number, name, English name) and
// closes rows.
func scanSpecials(rows *sql.Rows) ([]tmdbSpecial, error) {
	defer rows.Close()
	var out []tmdbSpecial
	for rows.Next() {
		var sp tmdbSpecial
		var name, english string
		if err := rows.Scan(&sp.id, &sp.number, &name, &english); err != nil {
			return nil, err
		}
		for _, n := range []string{name, english} {
			if words(n) != "" {
				sp.names = append(sp.names, n)
			}
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// specialKeys are the keys a specials file's rows take from the titles its
// name gives, nil when they stay as their numbers say.
func specialKeys(f *specialFile, specials []tmdbSpecial) map[string]string {
	name := " " + words(strings.TrimSuffix(f.name, path.Ext(f.name))) + " "
	type found struct {
		special tmdbSpecial
		at      int
	}
	var named []found
	byNumber := map[int]tmdbSpecial{}
	for _, sp := range specials {
		byNumber[sp.number] = sp
		at := -1
		for _, n := range sp.names {
			// Whole words only: "Free" isn't in "Freedom".
			if i := strings.Index(name, " "+words(n)+" "); i >= 0 && (at < 0 || i < at) {
				at = i
			}
		}
		if at >= 0 {
			named = append(named, found{sp, at})
		}
	}
	if len(named) != len(f.rows) {
		return nil
	}
	// Its numbers' specials named in it already: it is those.
	same := true
	for _, r := range f.rows {
		sp, ok := byNumber[r.number]
		same = same && ok && slices.ContainsFunc(named, func(n found) bool { return n.special.id == sp.id })
	}
	if same {
		return nil
	}
	slices.SortFunc(named, func(a, b found) int { return a.at - b.at })
	out := map[string]string{}
	for i, r := range f.rows {
		out[r.id] = "series/tmdb/" + f.series + "/e" + strconv.Itoa(named[i].special.id)
	}
	return out
}

// nonWord is what isn't a letter or a digit.
var nonWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// words is a name as lowercase words, one space apart, accents kept.
func words(name string) string {
	return strings.TrimSpace(nonWord.ReplaceAllString(strings.ToLower(name), " "))
}

// SpecialsWithoutEnglish lists the series (TMDB IDs) with a specials file
// whose specials season, or TMDB's own specials (own_specials), are kept
// without their English names: kept before they were, or never fetched
// in English.
func (s *Store) SpecialsWithoutEnglish(ctx context.Context) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT DISTINCT sr.tmdb FROM catalog_items c
		JOIN catalog_items sr ON sr.id = c.series_id AND sr.kind = 'series' AND sr.tmdb IS NOT NULL
		WHERE c.kind = 'episode' AND c.season_number = 0 AND c.file_name IS NOT NULL
			AND ((EXISTS (SELECT 1 FROM catalog_episodes e WHERE e.series = sr.tmdb AND e.season = 0)
				AND NOT EXISTS (SELECT 1 FROM catalog_episodes e WHERE e.series = sr.tmdb AND e.season = 0 AND e.name_en IS NOT NULL))
			OR (EXISTS (SELECT 1 FROM own_specials o WHERE o.series = sr.tmdb)
				AND NOT EXISTS (SELECT 1 FROM own_specials o WHERE o.series = sr.tmdb AND o.name_en IS NOT NULL)))
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var series string
		if err := rows.Scan(&series); err != nil {
			return nil, err
		}
		out = append(out, series)
	}
	return out, rows.Err()
}
