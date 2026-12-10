// Package identify tells which films and series of the libraries may not
// be the TMDB title they're taken for (reelid matched them wrong), and
// says why, for the control panel's Identification. Each reason is a sign,
// not a proof: an admin looks, and fixes or confirms.
package identify

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/overfin/server/internal/store"
)

// Reason is why a title may be wrong, as a code and in words.
type Reason struct {
	Code string `json:"code"` // no-tmdb, no-name, tmdb-tag, tmdb-gone, name, year, seasons, runtime, unsure, several
	Text string `json:"text"`
}

// Reasons says why t may not be the TMDB title it's taken for; none when
// nothing suggests it, when an admin chose or confirmed it, or when its
// folder names its TMDB ID (or one TMDB merged into it). A title taken
// for an ID TMDB removed, with none known to take over, is said to be,
// an admin's choice included.
func Reasons(t store.LibraryTitle) []Reason {
	if now, gone := t.Gone[t.Kind+"/"+t.TMDB]; gone && now == "" && t.TMDB != "" {
		return []Reason{{"tmdb-gone", fmt.Sprintf("TMDB removed TMDB %s, the title it's taken for.", t.TMDB)}}
	}
	if t.Overridden {
		return nil
	}
	if t.TMDB == "" {
		return []Reason{{"no-tmdb", "Not matched to a TMDB title."}}
	}
	named := parse(t.FolderName)
	if named.name == "" && t.Kind == "movie" {
		named = parseFile(t.FileName)
	}
	if tags := tagsOf(t); len(tags) > 0 {
		for _, tag := range tags {
			if tag == t.TMDB || t.Gone[t.Kind+"/"+tag] == t.TMDB {
				return nil
			}
		}
		return []Reason{{"tmdb-tag", fmt.Sprintf("Its folder or file says TMDB %s; it's taken for TMDB %s.", tags[0], t.TMDB)}}
	}
	return checks(t, named)
}

// checks are the doubts the files raise about the TMDB title they're taken
// for: its name, its year, a series' seasons, a film's length.
func checks(t store.LibraryTitle, named named) []Reason {
	var out []Reason
	if t.TMDBName != "" && named.name != "" && !matches(named.name, t) {
		text := fmt.Sprintf("Named “%s” here; TMDB calls it “%s”", named.name, t.TMDBName)
		if o := t.Details.OriginalName; o != "" && o != t.TMDBName {
			text += fmt.Sprintf(" (originally “%s”)", o)
		}
		out = append(out, Reason{"name", text + "."})
	}
	if named.year > 0 && t.TMDBYear > 0 && abs(named.year-t.TMDBYear) > 1 {
		out = append(out, Reason{"year", fmt.Sprintf("From %d here; TMDB says %d.", named.year, t.TMDBYear)})
	}
	if r, ok := seasons(t); ok {
		out = append(out, r)
	}
	if r, ok := runtimeDoubt(t); ok {
		out = append(out, r)
	}
	return out
}

// runtimeDoubt compares a film's length with TMDB's: half again as long,
// or less than two thirds, isn't another cut of it (an extended edition
// runs about a third longer).
func runtimeDoubt(t store.LibraryTitle) (Reason, bool) {
	if t.Kind != "movie" || t.RuntimeMs <= 0 || t.Details.Runtime <= 0 {
		return Reason{}, false
	}
	here, there := int(t.RuntimeMs/60_000), t.Details.Runtime
	if here == 0 {
		return Reason{}, false // under a minute: not a length to judge by
	}
	if abs(here-there) > 15 && (2*here > 3*there || 3*here < 2*there) {
		return Reason{"runtime", fmt.Sprintf("%d minutes here; TMDB says %d.", here, there)}, true
	}
	return Reason{}, false
}

// seasons compares a series' episodes with TMDB's: far more here than TMDB
// lists in all (half again, and a few), then says where: seasons TMDB
// doesn't list, or with more episodes than it lists. A few more (double
// episodes split in two) or seasons numbered otherwise (anime TMDB lists
// as one season) aren't signs. Specials aside.
func seasons(t store.LibraryTitle) (Reason, bool) {
	if t.Kind != "series" || len(t.Details.Seasons) == 0 {
		return Reason{}, false
	}
	listed := map[int]int{}
	total, have := 0, 0
	for _, s := range t.Details.Seasons {
		listed[s.Number] = s.EpisodeCount
		if s.Number > 0 {
			total += s.EpisodeCount
		}
	}
	for n, c := range t.Episodes {
		if n > 0 {
			have += c
		}
	}
	if 2*have <= 3*total+4 {
		return Reason{}, false
	}
	var numbers []int
	for n := range t.Episodes {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	var notes []string
	for _, n := range numbers {
		have := t.Episodes[n]
		count, ok := listed[n]
		switch {
		case n == 0:
		case !ok:
			notes = append(notes, fmt.Sprintf("season %d isn't on TMDB", n))
		case count > 0 && have > count:
			notes = append(notes, fmt.Sprintf("season %d has %d episodes here, %d on TMDB", n, have, count))
		}
	}
	if len(notes) == 0 {
		return Reason{}, false
	}
	if len(notes) > 3 {
		notes = append(notes[:3], "…")
	}
	text := strings.Join(notes, "; ")
	return Reason{"seasons", strings.ToUpper(text[:1]) + text[1:] + "."}, true
}

// matches says whether a name from the files is one of the title's names
// on TMDB (its name, its original name, its alternative titles and
// translations), letters and digits only, case and accents aside; or one
// contains the other, for subtitles left out on one side.
func matches(name string, t store.LibraryTitle) bool {
	want := simple(name)
	if want == "" {
		return true
	}
	for _, n := range append([]string{t.TMDBName, t.Details.OriginalName}, t.Details.Names...) {
		got := simple(n)
		if got == "" {
			continue
		}
		if got == want || (len(got) >= 4 && len(want) >= 4 && (strings.Contains(got, want) || strings.Contains(want, got))) {
			return true
		}
	}
	return false
}

// simple is a name with only its letters and digits, lower case, without
// accents, "&" read as "and".
func simple(s string) string {
	s = store.Fold(strings.ReplaceAll(s, "&", " and "))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// tagsOf are the TMDB IDs a title's folder and file name.
func tagsOf(t store.LibraryTitle) []string {
	var tags []string
	for _, n := range []named{parse(t.FolderName), parseFile(t.FileName)} {
		if tag := n.tmdb; tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
