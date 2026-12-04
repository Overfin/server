package api

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"

	"github.com/overfin/server/internal/library"
	"github.com/overfin/server/internal/store"
)

// Library listings answered from the catalog's index. What the profile
// may see is its access: the index keeps only that, and the total counts
// only that (rule 43).

// listKinds are the kinds a listing may ask for: films and series
// (seasons and episodes are on their series' page).
var listKinds = []string{"movie", "series"}

// listSorts are the orders a listing may ask for.
var listSorts = []string{"name", "premiereDate", "addedAt", "communityRating", "rank", "lastPlayed", "random"}

var seedValue = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)

// nameValue accepts genre names: printable, short, and without "|" or
// control characters.
var nameValue = regexp.MustCompile(`^[^|\x00-\x1f\x7f]{1,128}$`)

// listQuery is a listing's query as the index answers it, every value
// checked; false for one out of range.
func listQuery(q url.Values) (store.ListQuery, bool) {
	lq := store.ListQuery{Sort: q.Get("sort"), Genres: q["genre"]}
	if lq.Sort == "" {
		lq.Sort = "name"
	}
	if !slices.Contains(listSorts, lq.Sort) {
		return store.ListQuery{}, false
	}
	switch q.Get("order") {
	case "", "asc":
	case "desc":
		lq.Descending = true
	default:
		return store.ListQuery{}, false
	}
	if s := q.Get("seed"); s != "" && (lq.Sort != "random" || !seedValue.MatchString(s)) {
		return store.ListQuery{}, false
	}
	if len(q["kind"]) == 0 || len(q["kind"]) > 10 {
		return store.ListQuery{}, false
	}
	for _, k := range q["kind"] {
		if !slices.Contains(listKinds, k) {
			return store.ListQuery{}, false
		}
		lq.Kinds = append(lq.Kinds, k)
	}
	// Genres are TMDB's, filtered by the index: only checked here.
	if len(lq.Genres) > 10 {
		return store.ListQuery{}, false
	}
	for _, g := range lq.Genres {
		if !nameValue.MatchString(g) {
			return store.ListQuery{}, false
		}
	}
	for param, dst := range map[string]*int{"yearFrom": &lq.YearFrom, "yearTo": &lq.YearTo} {
		if s := q.Get(param); s != "" {
			y, err := strconv.Atoi(s)
			if err != nil || y < 1800 || y > 9999 {
				return store.ListQuery{}, false
			}
			*dst = y
		}
	}
	if s := q.Get("library"); s != "" {
		id, ok := library.Unwrap(library.LibraryPrefix, s)
		if !ok {
			return store.ListQuery{}, false
		}
		lq.LibraryID = id
	}
	for param, dst := range map[string]**bool{"played": &lq.Played, "favorite": &lq.Favorite} {
		if s := q.Get(param); s != "" {
			b, err := strconv.ParseBool(s)
			if err != nil {
				return store.ListQuery{}, false
			}
			*dst = &b
		}
	}
	if s := q.Get("inProgress"); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			return store.ListQuery{}, false
		}
		lq.InProgress = b
	}
	return lq, true
}
