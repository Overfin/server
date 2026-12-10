package identify

import (
	"regexp"
	"strconv"
	"strings"
)

// Reading folder and file names: what a title is called there, its year,
// the IDs written in it, and an episode's numbers.

// named is what a folder or a file name says: a title, its year, and the
// IDs it carries ("[tmdbid-949]", "[imdbid-tt0113277]", "[tvdbid-81189]",
// as Radarr and Sonarr write them).
type named struct {
	name             string
	year             int
	tmdb, imdb, tvdb string
}

var (
	tmdbTag   = regexp.MustCompile(`(?i)[\[{(]\s*tmdb(?:id)?\s*[-=:]\s*(\d{1,9})\s*[\]})]`)
	imdbTag   = regexp.MustCompile(`(?i)[\[{(]\s*(?:imdb(?:id)?\s*[-=:]\s*)?(tt\d{5,10})\s*[\]})]`)
	tvdbTag   = regexp.MustCompile(`(?i)[\[{(]\s*tvdb(?:id)?\s*[-=:]\s*(\d{1,9})\s*[\]})]`)
	brackets  = regexp.MustCompile(`[\[{][^\]}]*[\]}]`)
	extension = regexp.MustCompile(`\.[A-Za-z0-9]{2,4}$`)
	yearIn    = regexp.MustCompile(`(?:^|[\s._(\[-])((?:19|20)\d{2})(?:$|[\s._)\]-])`)
	// group is a release group at the end of a scene name ("-SPARKS").
	group = regexp.MustCompile(`-[A-Za-z0-9]{2,15}$`)
)

// releaseTags are words of a release's description, never of a title's
// name: where a name without a year stops ("The.Candidate.1080p.WEB").
// Languages and editions aren't here: "The French Connection",
// "Extended" are names too.
var releaseTags = map[string]bool{
	"480p": true, "576p": true, "720p": true, "1080p": true, "1080i": true, "2160p": true, "4k": true, "uhd": true,
	"bluray": true, "blu-ray": true, "bdrip": true, "brrip": true, "bdremux": true, "remux": true, "web": true, "web-dl": true,
	"webdl": true, "webrip": true, "hdtv": true, "hdrip": true, "dvdrip": true, "dvdr": true, "dvd": true,
	"x264": true, "x265": true, "h264": true, "h265": true, "h.264": true, "h.265": true, "hevc": true, "avc": true,
	"av1": true, "xvid": true, "divx": true, "10bit": true, "hdr": true, "hdr10": true, "dv": true,
	"aac": true, "ac3": true, "dts": true, "truehd": true, "atmos": true, "flac": true, "ddp": true, "dd5": true,
	"multi": true, "vostfr": true, "truefrench": true, "subfrench": true, "vff": true, "vfq": true,
}

// parseFile reads a file's name: its extension first taken off.
func parseFile(s string) named {
	return parse(extension.ReplaceAllString(strings.TrimSpace(s), ""))
}

// parse reads a folder's name, or a file's without its extension (see
// parseFile), such as "Heat (1995) [tmdbid-949]" or
// "The.Candidate.2023.1080p.WEB-GROUP". Nothing is taken off its end as an
// extension: a folder has none ("Doctor.Who", "Se7en.1995"), and an
// episode's name may end in a short word ("The.End").
func parse(s string) named {
	var n named
	n.tmdb = numberID(tmdbTag, s)
	n.tvdb = numberID(tvdbTag, s)
	if m := imdbTag.FindStringSubmatch(s); m != nil {
		n.imdb = strings.ToLower(m[1])
	}
	s = strings.TrimSpace(brackets.ReplaceAllString(s, " "))
	// The year: the last one with a name before it ("1917 (2019)" is
	// 1917, from 2019; "1917" alone is a name).
	// Each search goes on right after a year's digits, not after the
	// separator that follows it: in "Blade.Runner.2049.2017" that dot is
	// also the one before 2017.
	cut := len(s)
	for at := 0; at < len(s); {
		m := yearIn.FindStringSubmatchIndex(s[at:])
		if m == nil {
			break
		}
		start, end := at+m[2], at+m[3]
		if strings.Trim(s[:start], " ._([-") != "" {
			n.year, _ = strconv.Atoi(s[start:end])
			cut = start
		}
		at = end
	}
	words := strings.Fields(strings.NewReplacer(".", " ", "_", " ").Replace(s[:cut]))
	if n.year == 0 {
		// Without a year, the name stops at the release's description, and
		// a scene name's group goes.
		for i, w := range words {
			if i > 0 && isReleaseTag(w) {
				words = words[:i]
				break
			}
		}
		if len(words) > 1 {
			words[len(words)-1] = group.ReplaceAllString(words[len(words)-1], "")
		}
	}
	n.name = strings.Trim(strings.Join(strings.Fields(strings.Join(words, " ")), " "), " -([")
	return n
}

// isReleaseTag says whether a word describes a release ("1080p",
// "WEB-DL", "x264-GROUP").
func isReleaseTag(w string) bool {
	w = strings.ToLower(strings.Trim(w, "()[]-"))
	if releaseTags[w] {
		return true
	}
	before, _, found := strings.Cut(w, "-")
	return found && releaseTags[before]
}

// numberID is the number tag finds in s, as TMDB and TVDB write them
// ("0949" is 949, and 0 is none); "" without one.
func numberID(tag *regexp.Regexp, s string) string {
	m := tag.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	if id, _ := strconv.Atoi(m[1]); id > 0 {
		return strconv.Itoa(id)
	}
	return ""
}

// episodeMark is where an episode's numbers are in its file's name:
// "S01E02", "s1e2-e3", "S01E01E02", "1x02", and the ranges "S01E01-02"
// and "1x01-1x02" (a hyphen straight after the number: "S01E01 - 24
// Hours" keeps its title's number).
var episodeMark = regexp.MustCompile(`(?i)(?:^|[\s._-])(?:s\d{1,4}[\s._-]?e\d{1,4}(?:[\s._-]?-?[\s._-]?e\d{1,4}|-\d{1,4})*|\d{1,2}x\d{2,4}(?:-(?:\d{1,2}x)?\d{2,4})*)(?:$|[\s._-])`)

// Title is the name and year people see a film, a series or an episode by
// while it isn't identified, read by Overfin from its folder's and its
// file's names: a film's from its folder when that carries a year or an ID
// ("Heat (1995) [tmdbid-949]"), else from its file
// ("Heat.1995.1080p.BluRay.mkv" in "Movies"), else its folder's name; a
// series' from its folder; an episode's from what its file's name says
// after its numbers ("Show.S01E02.The.Title.1080p.mkv": "The Title"), with
// no year. A season has none: its number names it.
func Title(kind, folder, file string) (name string, year int) {
	switch kind {
	case "movie":
		n, f := parse(folder), parseFile(file)
		if n.name == "" || n.year == 0 && n.tmdb == "" && n.imdb == "" && n.tvdb == "" && f.name != "" {
			n = f
		}
		return n.name, n.year
	case "series":
		n := parse(folder)
		return n.name, n.year
	case "episode":
		file = extension.ReplaceAllString(strings.TrimSpace(file), "")
		m := episodeMark.FindStringIndex(file)
		if m == nil {
			return "", 0
		}
		n := parse(file[m[1]:])
		if words := strings.Fields(n.name); len(words) > 0 && isReleaseTag(words[0]) {
			return "", 0
		}
		return n.name, 0
	}
	return "", 0
}
