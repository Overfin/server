package store

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"strings"

	"modernc.org/sqlite"
)

// FoldTag is a tag as tags compare: regardless of case, for every letter
// (SQLite's NOCASE only folds A to Z, so "Épouvante" wasn't "épouvante").
func FoldTag(s string) string { return strings.ToLower(s) }

func init() {
	// fold(x) is FoldTag in SQL.
	sqlite.MustRegisterDeterministicScalarFunction("fold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			return FoldTag(v), nil
		case []byte:
			return FoldTag(string(v)), nil
		}
		return args[0], nil
	})
}

// Access is what a profile may see of the library, when it's limited:
// titles for its age (kids profiles), in the libraries it
// gets, and without the tags hidden from it (SECURITY.md rules 41 and 42).
type Access struct {
	// Ceiling, when set, holds a kids profile to its ratings.
	Ceiling *Ceiling
	// Libraries, when not nil, are the only libraries it gets (by
	// library ID); empty, it gets none.
	Libraries []string
	// BlockedTags are hidden from it, on a title or on its series or
	// season; matched regardless of case.
	BlockedTags []string
	// Categories, when not nil, are the only categories it sees (a title
	// in any of them; a season or an episode by its series); empty, none.
	// TemplateCategories are its account template's, the same way: a title
	// must pass both.
	Categories, TemplateCategories []*CategoryFilter
}

// TrustedOnly says whether the access takes paired servers' titles only
// from those the operator trusts with profiles that have an age limit
// (decided 2026-11-29): a profile with a ceiling does.
func (a *Access) TrustedOnly() bool {
	return a != nil && a.Ceiling != nil
}

// Limited says whether the access keeps the profile to what the
// libraries have: no title that no library has.
func (a *Access) Limited() bool {
	return a != nil && (a.Libraries != nil || a.Categories != nil || a.TemplateCategories != nil)
}

// Unrestricted says whether the access keeps nothing out at all: it is
// the whole library, as an operator sees it. The genre list reads its
// kept counts only then (migration 169).
func (a *Access) Unrestricted() bool {
	return a == nil || (a.Ceiling == nil && len(a.BlockedTags) == 0 &&
		a.Libraries == nil && a.Categories == nil && a.TemplateCategories == nil)
}

// inAny is a list of categories as SQL, for the catalog_items row named
// table: in any of them.
func inAny(table string, cats []*CategoryFilter) (string, []any) {
	if len(cats) == 0 {
		return "0 = 1", nil
	}
	var conds []string
	var args []any
	for _, c := range cats {
		own, a := c.itemIn(table)
		ser, b := c.itemIn("ser")
		// Excepting a category by TMDB's data (genres, tags, languages)
		// can't be told before the title's page is fetched (a just-added
		// one): hidden until it is (rule 42), as with hidden tags.
		if c.exceptsByDetails() {
			own, ser = "("+own+" AND "+detailsKnown(table)+")", "("+ser+" AND "+detailsKnown("ser")+")"
		}
		conds = append(conds, `(CASE WHEN `+table+`.kind IN ('movie', 'series') THEN `+own+`
			ELSE EXISTS (SELECT 1 FROM catalog_items ser WHERE ser.id = `+table+`.series_id AND `+ser+`) END)`)
		args = append(append(args, a...), b...)
	}
	return "(" + strings.Join(conds, " OR ") + ")", args
}

// exceptsByDetails says whether the filter excepts a category by TMDB's
// data of a title.
func (f *CategoryFilter) exceptsByDetails() bool {
	for _, x := range f.Except {
		if len(x.Genres) > 0 || len(x.Tags) > 0 || len(x.Languages) > 0 {
			return true
		}
	}
	return false
}

// detailsKnown is SQL saying TMDB's data of the film or series row named
// table is known: its page fetched, or asked and nothing kept; or it has
// no TMDB ID to know it by.
func detailsKnown(table string) string {
	return `(` + table + `.tmdb IS NULL
		OR EXISTS (SELECT 1 FROM catalog_titles t WHERE t.kind = ` + table + `.kind AND t.tmdb = ` + table + `.tmdb AND t.details_at IS NOT NULL)
		OR EXISTS (SELECT 1 FROM artwork_fetched f WHERE f.key = ` + table + `.kind || '/tmdb/' || ` + table + `.tmdb))`
}

// AccessOf returns what a profile may see, or nil when it may see
// everything.
func AccessOf(p *Profile) *Access {
	a := &Access{Libraries: p.Libraries, BlockedTags: p.BlockedTags}
	if p.Kind == "kids" {
		// No age chosen yet: nothing (no title's age is below 0).
		a.Ceiling = &Ceiling{MaxAge: -1}
		if p.MaxAge != nil {
			a.Ceiling.MaxAge = *p.MaxAge
		}
	}
	if a.Ceiling == nil && a.Libraries == nil && len(a.BlockedTags) == 0 {
		return nil
	}
	return a
}

// GetsLibrary says whether the access allows a library.
func (a *Access) GetsLibrary(id string) bool {
	if a == nil || a.Libraries == nil {
		return true
	}
	for _, l := range a.Libraries {
		if l == id {
			return true
		}
	}
	return false
}

// Blocks says whether one of tags is hidden.
func (a *Access) Blocks(tags []string) bool {
	if a == nil {
		return false
	}
	for _, t := range tags {
		for _, b := range a.BlockedTags {
			if FoldTag(t) == FoldTag(b) {
				return true
			}
		}
	}
	return false
}

// itemAllowed is the access as SQL, for the catalog_items row named table.
func (a Access) itemAllowed(table string) (string, []any) {
	var conds []string
	var args []any
	if a.Ceiling != nil {
		c, ca := a.Ceiling.itemAllowed(table)
		conds, args = append(conds, c), append(args, ca...)
	}
	if a.Libraries != nil {
		if len(a.Libraries) == 0 {
			conds = append(conds, "0 = 1")
		} else {
			conds = append(conds, table+".library_id IN ("+marks(len(a.Libraries))+")")
			for _, l := range a.Libraries {
				args = append(args, l)
			}
		}
	}
	if len(a.BlockedTags) > 0 {
		// TMDB's keywords of the film or the series (an episode's or a
		// season's series).
		conds = append(conds, `NOT EXISTS (SELECT 1 FROM catalog_items s JOIN catalog_title_keywords k ON k.kind = s.kind AND k.tmdb = s.tmdb
			WHERE s.id IN (`+table+`.id, coalesce(`+table+`.series_id, '')) AND s.kind IN ('movie', 'series')
			AND k.folded IN (`+marks(len(a.BlockedTags))+`))`)
		for _, t := range a.BlockedTags {
			args = append(args, FoldTag(t))
		}
		// Nor one whose keywords aren't known yet (its TMDB page not
		// fetched yet, a just-added film): hidden until they are, as titles
		// no library has are (TitlesTagFree). A file TMDB doesn't identify,
		// or whose page TMDB no longer has (asked, and nothing kept), has no
		// keywords to hide it by, and stays.
		conds = append(conds, `NOT EXISTS (SELECT 1 FROM catalog_items s
			WHERE s.id IN (`+table+`.id, coalesce(`+table+`.series_id, '')) AND s.kind IN ('movie', 'series') AND s.tmdb IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM catalog_titles t WHERE t.kind = s.kind AND t.tmdb = s.tmdb AND t.details_at IS NOT NULL)
			AND NOT EXISTS (SELECT 1 FROM artwork_fetched f WHERE f.key = s.kind || '/tmdb/' || s.tmdb))`)
		// A paired server's film or series, as listings give it
		// (listedRows): by its own, known.
		conds = append(conds, `(`+table+`.id NOT GLOB '`+PeerItemPrefix+`*'
			OR (EXISTS (SELECT 1 FROM catalog_titles t WHERE t.kind = `+table+`.kind AND t.tmdb = `+table+`.tmdb AND t.details_at IS NOT NULL)
				AND NOT EXISTS (SELECT 1 FROM catalog_title_keywords k WHERE k.kind = `+table+`.kind AND k.tmdb = `+table+`.tmdb
				AND k.folded IN (`+marks(len(a.BlockedTags))+`))))`)
		for _, t := range a.BlockedTags {
			args = append(args, FoldTag(t))
		}
	}
	for _, cats := range [][]*CategoryFilter{a.Categories, a.TemplateCategories} {
		if cats != nil {
			c, ca := inAny(table, cats)
			conds, args = append(conds, c), append(args, ca...)
		}
	}
	if len(conds) == 0 {
		return "1 = 1", nil
	}
	return "(" + strings.Join(conds, " AND ") + ")", args
}

// AllowedItems says which of the library's items (by item ID) the
// access allows. Items the index doesn't have aren't in the answer: the
// caller decides about them.
func (s *Store) AllowedItems(ctx context.Context, a Access, itemIDs []string) (allowed, indexed map[string]bool, err error) {
	allowed, indexed = map[string]bool{}, map[string]bool{}
	cond, args := a.itemAllowed("i")
	for start := 0; start < len(itemIDs); start += 500 {
		chunk := itemIDs[start:min(start+500, len(itemIDs))]
		// NULL (a copy with no library, under a library rule) is not
		// allowed, as in a WHERE; scanned as it is, it failed the whole read.
		q := `SELECT id, coalesce(` + cond + `, 0) FROM catalog_items i WHERE id IN (` + marks(len(chunk)) + `)`
		ca := make([]any, 0, len(args)+len(chunk))
		ca = append(ca, args...)
		for _, id := range chunk {
			ca = append(ca, id)
		}
		rows, err := s.read.QueryContext(ctx, q, ca...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id string
			var ok bool
			if err := rows.Scan(&id, &ok); err != nil {
				rows.Close()
				return nil, nil, err
			}
			indexed[id] = true
			if ok {
				allowed[id] = true
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	return allowed, indexed, nil
}

// CatalogTags lists the library's tags (TMDB's keywords of its films and
// series), for choosing which to hide.
func (s *Store) CatalogTags(ctx context.Context) ([]string, error) {
	return s.ids(ctx, `SELECT min(k.keyword) FROM catalog_title_keywords k
		WHERE EXISTS (SELECT 1 FROM catalog_items i WHERE i.kind = k.kind AND i.tmdb = k.tmdb)
		GROUP BY k.folded ORDER BY k.folded`)
}

// SetProfileAccess changes the libraries a profile gets (nil: every
// library) and the tags hidden from it, within its account.
func (s *Store) SetProfileAccess(ctx context.Context, accountID, profileID string, libraries, blockedTags []string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET libraries = ?, blocked_tags = ? WHERE id = ? AND account_id = ?`,
		jsonList(libraries), jsonList(blockedTags), profileID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// jsonList stores a list as JSON, nil as NULL.
func jsonList(l []string) any {
	if l == nil {
		return nil
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// scanList reads a list stored by jsonList.
func scanList(v *string) []string {
	if v == nil {
		return nil
	}
	out := []string{}
	_ = json.Unmarshal([]byte(*v), &out)
	return out
}

// TitlesTagFree says, of titles no library has, by "kind/tmdb"
// ("movie/550"), which may be shown to a profile with tags hidden: those
// whose TMDB keywords Overfin already has (it fetched their details) and
// carry none of the hidden tags. Overfin asks TMDB nothing for it: a title
// whose keywords aren't known yet stays hidden.
func (s *Store) TitlesTagFree(ctx context.Context, hidden []string, keys []string) (map[string]bool, error) {
	out := map[string]bool{}
	if keys = plainKeys(keys); len(keys) == 0 {
		return out, nil
	}
	args := []any{jsonList(keys)}
	blocked := "0 = 1"
	if len(hidden) > 0 {
		blocked = "k.folded IN (" + marks(len(hidden)) + ")"
		for _, t := range hidden {
			args = append(args, FoldTag(t))
		}
	}
	rows, err := s.read.QueryContext(ctx, `SELECT j.value FROM json_each(?) j
		JOIN catalog_titles t ON t.kind = `+keyKind+` AND t.tmdb = `+keyTMDB+` AND t.details_at IS NOT NULL
		WHERE NOT EXISTS (SELECT 1 FROM catalog_title_keywords k WHERE k.kind = t.kind AND k.tmdb = t.tmdb AND `+blocked+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}
