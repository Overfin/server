// Package personal reads what someone did on another Jellyfin server (what
// they watched, where they stopped, their favorites), signed in as them
// there, so Overfin can copy it into one of their profiles here.
package personal

import (
	"context"
	"errors"
	"regexp"
	"strconv"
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
// show's and its numbers (store.TitleKeys). What can't be named that way
// is left out; skipped counts it.
func FromServer(ctx context.Context, jf *Server, a Auth, userID string) (states []store.Personal, skipped int, err error) {
	items := map[string]item{}
	for _, q := range []query{
		{Types: []string{"Movie", "Episode"}, IsPlayed: true},
		{Types: []string{"Movie", "Episode"}, Resumable: true},
		{Types: []string{"Movie", "Episode", "Series"}, IsFavorite: true},
	} {
		for start := 0; ; start += pageSize {
			// The other server is another's: what it sends is bounded.
			if start >= copyLimit {
				return nil, 0, ErrTooMuch
			}
			q.StartIndex, q.Limit = start, pageSize
			page, err := jf.items(ctx, a, userID, q)
			if err != nil {
				return nil, 0, err
			}
			// More than asked: copyLimit would bound pages, not items.
			if len(page) > pageSize {
				return nil, 0, ErrTooMuch
			}
			for _, it := range page {
				if id, err := NormalizeID(it.Id); err == nil && it.UserData != nil {
					items[id] = it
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
			if id, err := NormalizeID(it.SeriesId); err == nil && shows[id] != "" &&
				it.ParentIndexNumber != nil && it.IndexNumber != nil {
				key = shows[id] + "/s" + strconv.Itoa(*it.ParentIndexNumber) + "/e" + strconv.Itoa(*it.IndexNumber)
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

// stateOf is what UserData says a profile did with a title.
func stateOf(key, itemID string, u userData) store.Personal {
	s := store.Personal{Title: key, ItemID: itemID, Played: u.Played, PlayCount: u.PlayCount, Favorite: u.IsFavorite}
	if u.PlaybackPositionTicks > 0 {
		s.PositionMs = u.PlaybackPositionTicks / 10_000
	}
	if t, err := time.Parse(time.RFC3339Nano, u.LastPlayedDate); err == nil {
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
