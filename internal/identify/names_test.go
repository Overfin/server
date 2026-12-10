package identify

import (
	"testing"
)

// Names as folders and files carry them: IDs of every kind, scene names
// with or without a year, and names that look like release tags but
// aren't.
func TestParseNames(t *testing.T) {
	for in, want := range map[string]named{
		"Spirited Away (2001) [imdbid-tt0245429]":     {name: "Spirited Away", year: 2001, imdb: "tt0245429"},
		"Dark (2017) [tvdbid-334824]":                 {name: "Dark", year: 2017, tvdb: "334824"},
		"Heat (1995) {imdb-TT0113277} [tmdbid-949]":   {name: "Heat", year: 1995, tmdb: "949", imdb: "tt0113277"},
		"Le Parrain [tt0068646]":                      {name: "Le Parrain", imdb: "tt0068646"},
		"The.Candidate.1080p.WEB-DL.x264-GROUP.mkv":   {name: "The Candidate"},
		"Some.Show.2160p.UHD.BluRay.mkv":              {name: "Some Show"},
		"Dune.Part.Two.2024.MULTi.2160p.WEB.H265-ABC": {name: "Dune Part Two", year: 2024},
		"The French Connection (1971)":                {name: "The French Connection", year: 1971},
		"The.French.Connection.REMUX.mkv":             {name: "The French Connection"},
		"Web (2013)":                                  {name: "Web", year: 2013},
		"Multi":                                       {name: "Multi"},
		"Mission-Impossible":                          {name: "Mission-Impossible"},
		"[tvdbid-0]":                                  {},
		// A year right after a name's own year-like number.
		"Blade.Runner.2049.2017.1080p.BluRay.x264-SPARKS": {name: "Blade Runner 2049", year: 2017},
		"1917.2019.1080p.BluRay.x264-SPARKS":              {name: "1917", year: 2019},
		"Blade Runner 2049 2017":                          {name: "Blade Runner 2049", year: 2017},
	} {
		if got := parse(in); got != want {
			t.Errorf("%q: %+v, want %+v", in, got, want)
		}
	}
}

// The name and year people see a title by while it isn't identified:
// common folder and file forms, dots and underscores, a year, the ID tags
// and the release's description dropped; a film's folder only when it
// says more than a library's or a genre's name.
func TestTitle(t *testing.T) {
	type want struct {
		name string
		year int
	}
	for _, c := range []struct {
		kind, folder, file string
		want
	}{
		{"movie", "Heat (1995) [tmdbid-949]", "Heat (1995) [tmdbid-949] - Bluray-1080p.mkv", want{"Heat", 1995}},
		{"movie", "Movies", "Heat.1995.1080p.BluRay.x264-SPARKS.mkv", want{"Heat", 1995}},
		{"movie", "Action", "The_Thing_1982_720p.mkv", want{"The Thing", 1982}},
		{"movie", "Le Parrain [imdbid-tt0068646]", "le.parrain.mkv", want{"Le Parrain", 0}},
		{"movie", "Collateral", "", want{"Collateral", 0}},
		{"movie", "", "Dune.Part.Two.2024.MULTi.2160p.WEB.H265-ABC.mkv", want{"Dune Part Two", 2024}},
		{"movie", "Films", "The.Candidate.1080p.WEB-DL.mkv", want{"The Candidate", 0}},
		{"series", "Dark (2017) [tvdbid-334824]", "", want{"Dark", 2017}},
		{"series", "The_Office_US", "", want{"The Office US", 0}},
		// A folder has no extension: its last word stays.
		{"series", "Doctor.Who", "", want{"Doctor Who", 0}},
		{"series", "The.Office.US", "", want{"The Office US", 0}},
		{"movie", "Se7en.1995", "se7en.mkv", want{"Se7en", 1995}},
		{"episode", "", "Dark.S01E02.Lies.1080p.WEB.H264-GRP.mkv", want{"Lies", 0}},
		{"episode", "", "Dark - S01E02 - Lies [WEBDL-1080p].mkv", want{"Lies", 0}},
		{"episode", "", "dark_s01e01-e02_secrets_2017.mkv", want{"secrets", 0}},
		{"episode", "", "Dark 1x03 Past and Present.mkv", want{"Past and Present", 0}},
		// Sonarr's ranges; a title starting with a number keeps it.
		{"episode", "", "Show - S01E01-02 - The Pilot.mkv", want{"The Pilot", 0}},
		{"episode", "", "Show 1x01-1x02 The Pilot.mkv", want{"The Pilot", 0}},
		{"episode", "", "Show 1x01-02 The Pilot.mkv", want{"The Pilot", 0}},
		{"episode", "", "Show - S01E01 - 24 Hours.mkv", want{"24 Hours", 0}},
		{"episode", "", "Dark.S01E04.1080p.WEB.mkv", want{"", 0}},
		// An episode's name ending in a short word keeps it.
		{"episode", "", "Show.S01E02.The.End.mkv", want{"The End", 0}},
		{"episode", "", "Show.S01E05.Into.the.Dark.mkv", want{"Into the Dark", 0}},
		{"episode", "", "Dark.S01E05.mkv", want{"", 0}},
		{"episode", "", "Dark - Episode 6.mkv", want{"", 0}},
		{"season", "", "", want{"", 0}},
	} {
		name, year := Title(c.kind, c.folder, c.file)
		if (want{name, year}) != c.want {
			t.Errorf("%s %q %q: %q %d, want %+v", c.kind, c.folder, c.file, name, year, c.want)
		}
	}
}
