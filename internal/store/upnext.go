package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// SeriesUpNext is the episode playing a series starts, for a profile: the
// one it's in the middle of (and where), else the one after the last it
// finished, else the first; among the episodes the libraries have, in
// order, specials last; with a, only those it allows. "" when the
// libraries have none.
func (s *Store) SeriesUpNext(ctx context.Context, profileID string, series TitleRef, a *Access) (key string, positionMs int64, err error) {
	lo, hi := keyRange(series.Key() + "/")
	allowed, args := "1 = 1", []any(nil)
	if a != nil {
		allowed, args = a.itemAllowed("catalog_items")
	}
	rows, err := s.read.QueryContext(ctx, `SELECT DISTINCT title_key, coalesce(shown_season, season_number) AS sn, coalesce(shown_episode, episode_number) AS en FROM catalog_items
		WHERE kind = 'episode' AND title_key >= ? AND title_key < ? AND season_number IS NOT NULL AND episode_number IS NOT NULL
		AND `+allowed+`
		ORDER BY sn = 0, sn, en`, append([]any{lo, hi}, args...)...)
	if err != nil {
		return "", 0, err
	}
	var episodes []TitleRef
	at := map[string]bool{}
	for rows.Next() {
		var k string
		var sn, en int
		if err := rows.Scan(&k, &sn, &en); err != nil {
			rows.Close()
			return "", 0, err
		}
		if r, ok := ParseTitleKey(k); ok && !at[k] {
			at[k] = true
			r.Season, r.Episode = sn, en
			episodes = append(episodes, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(episodes) == 0 {
		return "", 0, err
	}
	// The one in the middle, the latest first: watched before and started
	// again too, as Continue Watching has it (finishing one, or marking it
	// watched, puts its position back to 0).
	var title string
	var pos int64
	err = s.read.QueryRowContext(ctx, `SELECT title, position_ms FROM profile_titles
		WHERE profile_id = ? AND title >= ? AND title < ? AND position_ms > 0
		ORDER BY last_played_at DESC LIMIT 1`, profileID, lo, hi).Scan(&title, &pos)
	if err == nil {
		if at[title] {
			return title, pos, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	// The one after the last finished: the latest in the series when several
	// were finished at once, as when a season is marked played. The first
	// after the end.
	rows, err = s.read.QueryContext(ctx, `SELECT title FROM profile_titles
		WHERE profile_id = ? AND title >= ? AND title < ? AND played = 1
		AND coalesce(last_played_at, 0) = (SELECT max(coalesce(last_played_at, 0)) FROM profile_titles
			WHERE profile_id = ? AND title >= ? AND title < ? AND played = 1)`, profileID, lo, hi, profileID, lo, hi)
	if err != nil {
		return "", 0, err
	}
	var finished []TitleRef
	var latest *TitleRef
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return "", 0, err
		}
		if r, ok := ParseTitleKey(k); ok && r.Kind == "episode" {
			finished = append(finished, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", 0, err
	}
	places := Places{}
	if err := s.addPlaces(ctx, places, series); err != nil {
		return "", 0, err
	}
	for _, f := range finished {
		if r, ok := places.Of(f); ok && (latest == nil || r.Season > latest.Season ||
			(r.Season == latest.Season && r.Episode > latest.Episode)) {
			latest = &r
		}
	}
	if latest != nil {
		// Specials come next only after a special; after a special, the
		// next one not watched in TMDB's order (specials, then the
		// seasons), as Continue Watching has it: not the first episode,
		// which every regular one is "after" in specials-last order.
		var watched map[string]bool
		if latest.Season == 0 {
			if watched, err = s.playedIn(ctx, profileID, lo, hi); err != nil {
				return "", 0, err
			}
		}
		inOrder := slices.Clone(episodes)
		slices.SortStableFunc(inOrder, func(x, y TitleRef) int {
			return cmp.Or(cmp.Compare(x.Season, y.Season), cmp.Compare(x.Episode, y.Episode))
		})
		for _, e := range inOrder {
			if (e.Season > latest.Season || (e.Season == latest.Season && e.Episode > latest.Episode)) &&
				(e.Season > 0 || latest.Season == 0) && !watched[e.Key()] {
				return e.Key(), 0, nil
			}
		}
	}
	return episodes[0].Key(), 0, nil
}

// playedIn are the titles a profile finished, among keys from lo to hi.
func (s *Store) playedIn(ctx context.Context, profileID, lo, hi string) (map[string]bool, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT title FROM profile_titles
		WHERE profile_id = ? AND title >= ? AND title < ? AND played = 1`, profileID, lo, hi)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// DismissContinue takes a series out of a profile's Continue Watching: its
// next episode stays out until the profile watches the series again.
func (s *Store) DismissContinue(ctx context.Context, profileID string, series TitleRef, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO continue_dismissed (profile_id, series, dismissed_at) VALUES (?, ?, ?)
		ON CONFLICT (profile_id, series) DO UPDATE SET dismissed_at = excluded.dismissed_at`, profileID, s.CurrentKey(ctx, series.Key()), at.Unix())
	return err
}

// dismissed are the series a profile took out of Continue Watching, and
// when.
func (s *Store) dismissed(ctx context.Context, profileID string) (map[string]int64, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT series, dismissed_at FROM continue_dismissed WHERE profile_id = ?`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var at int64
		if err := rows.Scan(&k, &at); err != nil {
			return nil, err
		}
		out[k] = at
	}
	return out, rows.Err()
}

// DismissedSeries lists, for the data download, the series a profile took
// out of Continue Watching, by title key, with when.
func (s *Store) DismissedSeries(ctx context.Context, profileID string) (map[string]time.Time, error) {
	d, err := s.dismissed(ctx, profileID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(d))
	for k, at := range d {
		out[k] = time.Unix(at, 0).UTC()
	}
	return out, nil
}
