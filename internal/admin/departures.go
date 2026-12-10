package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/C0PT3R/reelid/analyse"
	"github.com/overfin/server/internal/store"
)

// maxDepartures caps the titles one ask may hold.
const maxDepartures = 500

// departureJSON is a title an app plans to remove: a film, a season (with
// its number) or a whole series, by TMDB ID; a series or a season by TVDB
// ID too, the season then numbered as its files are (TVDB's, Sonarr's);
// in the answer, with the date it's held until when someone wants it.
type departureJSON struct {
	Kind      string `json:"kind"`
	TMDB      string `json:"tmdbId,omitempty"`
	TVDB      string `json:"tvdbId,omitempty"`
	Season    *int   `json:"season,omitempty"`
	HoldUntil string `json:"holdUntil,omitempty"`
}

// anID says whether s is an ID: a positive number, written plainly.
func anID(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && strconv.Itoa(n) == s
}

// valid says whether the title is one: by one ID, of the right kind.
func (d departureJSON) valid() bool {
	if (d.TMDB == "") == (d.TVDB == "") || d.TMDB != "" && !anID(d.TMDB) || d.TVDB != "" && !anID(d.TVDB) {
		return false
	}
	switch d.Kind {
	case "movie":
		return d.Season == nil && d.TVDB == ""
	case "series":
		return d.Season == nil
	case "season":
		return d.Season != nil && *d.Season >= 0 && *d.Season <= 9999
	}
	return false
}

// keys are the title's keys: one for a film, a series or a season by TMDB
// ID; for a season by TVDB ID, the seasons (TMDB's) its files' episodes
// are in, the files named in TVDB's numbering (Frieren's S02 is TMDB's
// season 1, its episodes 29 to 38); none when the libraries don't have it.
func (p *Panel) keys(ctx context.Context, d departureJSON) ([]string, error) {
	tmdb := d.TMDB
	if d.TVDB != "" {
		var err error
		if tmdb, err = p.Store.SeriesOfTVDB(ctx, d.TVDB); err != nil || tmdb == "" {
			return nil, err
		}
	}
	switch {
	case d.Kind == "movie":
		return []string{"movie/tmdb/" + tmdb}, nil
	case d.Kind == "series":
		return []string{"series/tmdb/" + tmdb}, nil
	case d.TVDB == "":
		return []string{"series/tmdb/" + tmdb + "/s" + strconv.Itoa(*d.Season)}, nil
	}
	files, err := p.Store.EpisodeFiles(ctx, tmdb)
	if err != nil {
		return nil, err
	}
	return seasonsOfFiles(tmdb, files, *d.Season), nil
}

// seasonsOfFiles are the keys of the seasons (TMDB's) holding the files
// named in season n: each file's season as its name says it (reelid's
// reading).
func seasonsOfFiles(tmdb string, files []store.EpisodeFile, n int) []string {
	entries := make([]analyse.Entry, 0, len(files))
	tmdbSeason := map[string]int{}
	for _, f := range files {
		rel := f.Path
		if i := strings.Index(f.Path, "/"+f.Title+"/"); i >= 0 {
			rel = f.Path[i+1:]
		} else if strings.HasSuffix(f.Path, "/"+f.Title) {
			rel = f.Title // a file alone in the library, its own title
		}
		entries = append(entries, analyse.Entry{Path: rel, Size: 1})
		tmdbSeason[rel] = f.Season
	}
	seen := map[int]bool{}
	var keys []string
	for _, t := range analyse.Analyse(entries).Titles {
		for _, v := range t.Videos {
			s, ok := tmdbSeason[v.Path]
			if v.Season == n && ok && !seen[s] {
				seen[s] = true
				keys = append(keys, "series/tmdb/"+tmdb+"/s"+strconv.Itoa(s))
			}
		}
	}
	slices.Sort(keys)
	return keys
}

// appDepartures (POST /apps/v1/departures, history scope): an app that
// removes titles asks, before it does, which of them should wait. A title
// someone keeps for later or is partway through is held for a last watch
// (store.Depart), and those people see when it leaves; the app hears only
// until when, never who nor how many (SECURITY.md rule 85). It asks again
// at least hourly about what it still plans to remove, or the hold goes.
func (p *Panel) appDepartures(w http.ResponseWriter, r *http.Request) {
	if p.appKey(w, r, "history") == nil {
		return
	}
	var req struct {
		Titles []departureJSON `json:"titles"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || len(req.Titles) > maxDepartures {
		invalid(w, "titles: at most 500 films, seasons or series")
		return
	}
	for _, t := range req.Titles {
		if !t.valid() || t.HoldUntil != "" {
			invalid(w, "kind: movie by tmdbId, series by tmdbId or tvdbId, or season with its number")
			return
		}
	}
	titleKeys := make([][]string, len(req.Titles))
	var keys []string
	for i, t := range req.Titles {
		k, err := p.keys(r.Context(), t)
		if err != nil {
			p.fail(w, "reading the titles", err)
			return
		}
		titleKeys[i] = k
		keys = append(keys, k...)
	}
	var interests []store.ProfileTitle
	if p.Interests != nil {
		var err error
		if interests, err = p.Interests(r.Context()); err != nil {
			p.fail(w, "reading the watchlists", err)
			return
		}
	}
	wanted, err := p.Store.WantedTitles(r.Context(), interests)
	if err != nil {
		p.fail(w, "reading who wants what", err)
		return
	}
	held, err := p.Store.Depart(r.Context(), keys, wanted, time.Now())
	if err != nil {
		p.fail(w, "holding the titles", err)
		return
	}
	out := struct {
		Titles []departureJSON `json:"titles"`
	}{Titles: make([]departureJSON, 0, len(req.Titles))}
	for i, t := range req.Titles {
		// Held while any of its seasons is, until the last of them may go.
		var until time.Time
		for _, k := range titleKeys[i] {
			if at, ok := held[k]; ok && at.After(until) {
				until = at
			}
		}
		if !until.IsZero() {
			t.HoldUntil = until.UTC().Format(time.RFC3339)
		}
		out.Titles = append(out.Titles, t)
	}
	writeJSON(w, http.StatusOK, out)
}
