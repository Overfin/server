// Package personal reads what someone did on another Jellyfin server (what
// they watched, where they stopped, their favorites), signed in as them
// there, so Overfin can copy it into one of their profiles here.
package personal

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/overfin/server/internal/store"
)

// pageSize is how many items one request reads.
const pageSize = 500

// copyLimit bounds each list read from the other server (watched,
// started, favorites): far above a real history.
const copyLimit = 100_000

// ErrTooMuch: the other server sent more than any history holds.
var ErrTooMuch = errors.New("personal: the other server sent too many items")

// FromServer reads what a user did on another Jellyfin server (what they
// watched, where they stopped, their favorites), named by title keys so it
// joins with this server's titles whatever their item IDs: a film by its
// TMDB or IMDb ID, a show by its TMDB, TVDB or IMDb ID, an episode by its
// TMDB ID when the other server gives it (and its show's is TMDB's), else
// by its show's and its numbers (store.TitleKeys). What can't be named that way
// is left out; skipped counts it.
func FromServer(ctx context.Context, jf *Server, a Auth, userID string) (states []store.Personal, skipped int, err error) {
	items := map[string]item{}
	for _, q := range []query{
		{Types: []string{"Movie", "Episode"}, IsPlayed: true},
		{Types: []string{"Movie", "Episode"}, Resumable: true},
		{Types: []string{"Movie", "Episode", "Series"}, IsFavorite: true},
	} {
		for start := 0; ; start += pageSize {
			q.StartIndex, q.Limit = start, pageSize
			page, err := jf.items(ctx, a, userID, q)
			if err != nil {
				return nil, 0, err
			}
			// The other server is another's: what it sends is bounded
			// (copyLimit itself is fine: the page after it is empty).
			if start >= copyLimit {
				if len(page) > 0 {
					return nil, 0, ErrTooMuch
				}
				break
			}
			// More than asked: copyLimit would bound pages, not items.
			if len(page) > pageSize {
				return nil, 0, ErrTooMuch
			}
			for _, it := range page {
				if id, err := NormalizeID(it.Id); err == nil && it.UserData != nil {
					items[id] = kept(it)
				}
			}
			if len(page) < pageSize {
				break
			}
		}
	}

	// Episodes are named by their show: its IDs, read in batches.
	shows := map[string]string{} // show item ID → its key
	var wanted []string
	for _, it := range items {
		switch it.Type {
		case "Series":
			if id, err := NormalizeID(it.Id); err == nil {
				shows[id] = showKey(it.ProviderIds)
			}
		case "Episode":
			if id, err := NormalizeID(it.SeriesId); err == nil {
				wanted = append(wanted, id)
			}
		}
	}
	for len(wanted) > 0 {
		batch := wanted[:min(100, len(wanted))]
		wanted = wanted[len(batch):]
		var ask []string
		for _, id := range batch {
			if _, ok := shows[id]; !ok {
				ask = append(ask, id)
				shows[id] = ""
			}
		}
		if len(ask) == 0 {
			continue
		}
		page, err := jf.items(ctx, a, userID, query{IDs: ask, Limit: len(ask)})
		if err != nil {
			return nil, 0, err
		}
		for _, s := range page {
			// A series only: another server answering with a film would
			// put its episodes under a film's TMDB ID, another show's.
			if id, err := NormalizeID(s.Id); err == nil && s.Type == "Series" {
				shows[id] = showKey(s.ProviderIds)
			}
		}
	}

	for _, it := range items {
		key := ""
		switch it.Type {
		case "Movie":
			key = movieKey(it.ProviderIds)
		case "Series":
			key = showKey(it.ProviderIds)
		case "Episode":
			id, err := NormalizeID(it.SeriesId)
			show := shows[id]
			switch {
			case err != nil || show == "":
			case strings.HasPrefix(show, "series/tmdb/") && tmdbNumber(it.ProviderIds["Tmdb"]) != "":
				// TMDB's ID of the episode, where the other server gives
				// it: the episode whatever order its numbers are in there
				// (TVDB's, a DVD's).
				key = show + "/e" + tmdbNumber(it.ProviderIds["Tmdb"])
			case it.ParentIndexNumber != nil && it.IndexNumber != nil:
				key = show + "/s" + strconv.Itoa(*it.ParentIndexNumber) + "/e" + strconv.Itoa(*it.IndexNumber)
			}
		}
		// Only a key Overfin reads (numbers another server sends may be -1
		// or 123456): never a row nothing can find again.
		if _, ok := store.ParseTitleKey(key); key == "" || !ok {
			skipped++
			continue
		}
		states = append(states, stateOf(key, "", *it.UserData))
	}
	return states, skipped, nil
}

// kept is what's kept of an item until the end of the copy: the IDs the
// keys are made from, no longer than any real one; the rest the other
// server sent (one page can be 4 MiB, a copy 600 pages) is let go.
func kept(it item) item {
	ids := map[string]string{}
	for _, k := range []string{"Tmdb", "Tvdb", "Imdb"} {
		if v := it.ProviderIds[k]; v != "" && len(v) <= 20 {
			ids[k] = v
		}
	}
	it.ProviderIds = ids
	if len(it.Type) > 10 {
		it.Type = ""
	}
	if id, err := NormalizeID(it.SeriesId); err == nil {
		it.SeriesId = id
	} else {
		it.SeriesId = ""
	}
	if len(it.UserData.LastPlayedDate) > 40 {
		it.UserData.LastPlayedDate = ""
	}
	it.Id, _ = NormalizeID(it.Id) // checked by the caller
	return it
}

// stateOf is what UserData says a profile did with a title.
func stateOf(key, itemID string, u userData) store.Personal {
	s := store.Personal{Title: key, ItemID: itemID, Played: u.Played, PlayCount: max(u.PlayCount, 0), Favorite: u.IsFavorite}
	if u.PlaybackPositionTicks > 0 {
		s.PositionMs = u.PlaybackPositionTicks / 10_000
	}
	// A date to come (or before any) is the other server's mistake, kept
	// it would head the history until played again: none.
	if t, err := time.Parse(time.RFC3339Nano, u.LastPlayedDate); err == nil && t.After(time.Unix(0, 0)) && t.Before(time.Now().Add(24*time.Hour)) {
		s.LastPlayedAt = t
	}
	return s
}

// External IDs as they're checked before going into a key (SECURITY.md
// rule 2).
var (
	numberID = regexp.MustCompile(`^[0-9]{1,12}$`)
	imdbID   = regexp.MustCompile(`^tt[0-9]{1,12}$`)
)

// tmdbNumber is a TMDB ID as TMDB writes it, as the catalog keeps it
// ("0949" is 949, and 0 is none); "" when it isn't one.
func tmdbNumber(s string) string {
	if !numberID.MatchString(s) {
		return ""
	}
	n, err := strconv.Atoi(s)
	if err != nil || n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// movieKey names a film by its TMDB ID, else its IMDb ID; "" with neither.
func movieKey(ids map[string]string) string {
	switch {
	case tmdbNumber(ids["Tmdb"]) != "":
		return "movie/tmdb/" + tmdbNumber(ids["Tmdb"])
	case imdbID.MatchString(ids["Imdb"]):
		return "movie/imdb/" + ids["Imdb"]
	}
	return ""
}

// showKey names a show by its TMDB ID, else TVDB, else IMDb; "" with none.
func showKey(ids map[string]string) string {
	switch {
	case tmdbNumber(ids["Tmdb"]) != "":
		return "series/tmdb/" + tmdbNumber(ids["Tmdb"])
	case numberID.MatchString(ids["Tvdb"]):
		return "series/tvdb/" + ids["Tvdb"]
	case imdbID.MatchString(ids["Imdb"]):
		return "series/imdb/" + ids["Imdb"]
	}
	return ""
}
