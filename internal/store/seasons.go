package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// TitleDetails is a title's page as the catalog keeps it (as JSON, in
// catalog_titles.details): what TMDB says beyond its name, year and
// overview.
type TitleDetails struct {
	Genres  []string     `json:"genres"`
	Cast    []CastMember `json:"cast"`
	Seasons []SeasonInfo `json:"seasons"`
	// Runtime is in minutes: a film's, or a series' usual episode's.
	Runtime int    `json:"runtime,omitempty"`
	Tagline string `json:"tagline,omitempty"`
	// OriginalName is its name in its own language, Language that
	// language (ISO 639-1).
	OriginalName string `json:"originalName,omitempty"`
	Language     string `json:"language,omitempty"`
	// Names are its other names (alternative titles, translations).
	Names []string `json:"names,omitempty"`
	// TVDB is a series' TheTVDB ID, from TMDB; "" when it doesn't say.
	TVDB string `json:"tvdb,omitempty"`
	// Similar are the TMDB IDs of the titles of its kind TMDB recommends
	// with it, best first.
	Similar []string `json:"similar,omitempty"`
	// Crew are who directed and wrote a film, or created a series
	// (Character holds "Director", "Writer" or "Creator").
	Crew []CastMember `json:"crew,omitempty"`
	// ReleaseDate is a film's release or a series' first air date, and
	// LastAirDate a series' last episode's (YYYY-MM-DD, or "").
	ReleaseDate string `json:"releaseDate,omitempty"`
	LastAirDate string `json:"lastAirDate,omitempty"`
	// Studios made it; Networks air a series; Countries are where it
	// comes from (ISO 3166-1 alpha-2).
	Studios   []string `json:"studios,omitempty"`
	Networks  []string `json:"networks,omitempty"`
	Countries []string `json:"countries,omitempty"`
	// Status is a series' state (running, ended, canceled, planned);
	// SeasonCount and EpisodeCount, its size as TMDB counts it.
	Status       string `json:"status,omitempty"`
	SeasonCount  int    `json:"seasonCount,omitempty"`
	EpisodeCount int    `json:"episodeCount,omitempty"`
	// IMDb is its IMDb ID ("tt0133093"), "" when TMDB gives none;
	// Trailer, its trailer on YouTube or Vimeo, as a link.
	IMDb    string `json:"imdb,omitempty"`
	Trailer string `json:"trailer,omitempty"`
}

// CastMember is someone in a title's cast.
type CastMember struct {
	// TMDB is the person's TMDB ID; "" when unknown.
	TMDB      string `json:"tmdb,omitempty"`
	Name      string `json:"name"`
	Character string `json:"character"`
	Profile   string `json:"profile,omitempty"` // TMDB's path of their photo
}

// SeasonInfo is a season as its series' page lists it.
type SeasonInfo struct {
	Number       int    `json:"number"`
	Name         string `json:"name"`
	EpisodeCount int    `json:"episodeCount"`
	AirDate      string `json:"airDate,omitempty"` // YYYY-MM-DD, or ""
}

// Season is a season of a series, with its episodes, from TMDB.
type Season struct {
	Number    int
	Name      string
	Overview  string
	AirDate   string // YYYY-MM-DD, or ""
	Poster    string // a TMDB image path, or ""
	Episodes  []Episode
	FetchedAt time.Time
	// Arranged: as an order an admin chose has it, not TMDB's own.
	Arranged bool
}

// Episode is one episode of a season, from TMDB.
type Episode struct {
	ID     int // TMDB's, 0 when unknown
	Number int
	Name   string
	// NameEn is its name in English, kept for specials when the server's
	// language isn't English (files are named in it); "" else.
	NameEn   string
	Overview string
	AirDate  string
	Runtime  int // minutes, 0 when unknown
	Still    string
	// Rating and Votes are TMDB users' score of it, 0 and 0 when none;
	// Guests, its guest stars; Crew, who directed and wrote it (Character
	// holds "Director" or "Writer").
	Rating float64
	Votes  int
	Guests []CastMember
	Crew   []CastMember
}

// episodePeople is how an episode's guests and crew are kept, as JSON.
type episodePeople struct {
	Guests []CastMember `json:"guests,omitempty"`
	Crew   []CastMember `json:"crew,omitempty"`
}

// SetSeason replaces a series' season (by the series' TMDB ID), its
// episodes included, fetched at at.
func (s *Store) SetSeason(ctx context.Context, series string, se Season, at time.Time) error {
	done, ok := s.tmdbWrite(ctx)
	if !ok {
		return nil // TMDB's token was removed since this was fetched
	}
	defer done()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setSeason(ctx, tx, series, se, at); err != nil {
		return err
	}
	return tx.Commit()
}

// setSeason is SetSeason, in tx: as TMDB's own order has it, the season's
// files and marks then go by its episodes' IDs; arranged, only where its
// episodes' files are shown changes (episodekeys.go).
func setSeason(ctx context.Context, tx *sql.Tx, series string, se Season, at time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_seasons WHERE series = ? AND season = ?`, series, se.Number); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_seasons (series, season, name, overview, air_date, poster, fetched_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, series, se.Number, se.Name, se.Overview, nullString(se.AirDate),
		nullString(se.Poster), at.Unix()); err != nil {
		return err
	}
	for _, e := range se.Episodes {
		var people, rating, votes any
		if len(e.Guests)+len(e.Crew) > 0 {
			b, _ := json.Marshal(episodePeople{Guests: e.Guests, Crew: e.Crew})
			people = string(b)
		}
		if e.Votes > 0 {
			rating, votes = e.Rating, e.Votes
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_episodes (series, season, episode, name, overview, air_date, runtime, still, tmdb_id,
			rating, votes, people, name_en) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, series, se.Number, e.Number, e.Name, e.Overview, nullString(e.AirDate),
			nullInt(e.Runtime), nullString(e.Still), nullInt(e.ID), rating, votes, people, nullString(e.NameEn)); err != nil {
			return err
		}
	}
	if !se.Arranged {
		if err := keepOwnSeason(ctx, tx, series, se, at); err != nil {
			return err
		}
	}
	return showFiles(ctx, tx, series)
}

// SetOwnSeasons keeps a series' seasons as TMDB's own order has them,
// fetched at, while it's shown in another: which episode each file is.
func (s *Store) SetOwnSeasons(ctx context.Context, series string, seasons []Season, at time.Time) error {
	done, ok := s.tmdbWrite(ctx)
	if !ok {
		return nil // TMDB's token was removed since this was fetched
	}
	defer done()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, se := range seasons {
		if err := keepOwnSeason(ctx, tx, series, se, at); err != nil {
			return err
		}
	}
	if err := showFiles(ctx, tx, series); err != nil {
		return err
	}
	return tx.Commit()
}

// SeasonByTMDB returns a series' season with its episodes, in order, or nil
// when the catalog doesn't have it.
func (s *Store) SeasonByTMDB(ctx context.Context, series string, number int) (*Season, error) {
	se := Season{Number: number}
	var fetched int64
	err := s.read.QueryRowContext(ctx, `SELECT name, overview, coalesce(air_date, ''), coalesce(poster, ''), fetched_at
		FROM catalog_seasons WHERE series = ? AND season = ?`, series, number).
		Scan(&se.Name, &se.Overview, &se.AirDate, &se.Poster, &fetched)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	se.FetchedAt = time.Unix(fetched, 0)
	rows, err := s.read.QueryContext(ctx, `SELECT episode, name, overview, coalesce(air_date, ''), coalesce(runtime, 0),
		coalesce(still, ''), coalesce(tmdb_id, 0), coalesce(rating, 0), coalesce(votes, 0), coalesce(people, '')
		FROM catalog_episodes WHERE series = ? AND season = ? ORDER BY episode`, series, number)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Episode
		var people string
		if err := rows.Scan(&e.Number, &e.Name, &e.Overview, &e.AirDate, &e.Runtime, &e.Still, &e.ID, &e.Rating, &e.Votes, &people); err != nil {
			return nil, err
		}
		if people != "" {
			var p episodePeople
			if json.Unmarshal([]byte(people), &p) == nil {
				e.Guests, e.Crew = p.Guests, p.Crew
			}
		}
		se.Episodes = append(se.Episodes, e)
	}
	return &se, rows.Err()
}

// SeriesSeasonsKept returns a series' seasons as they're kept, with their
// episodes.
func (s *Store) SeriesSeasonsKept(ctx context.Context, series string) ([]Season, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT season FROM catalog_seasons WHERE series = ? ORDER BY season`, series)
	if err != nil {
		return nil, err
	}
	var numbers []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		numbers = append(numbers, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Season
	for _, n := range numbers {
		se, err := s.SeasonByTMDB(ctx, series, n)
		if err != nil {
			return nil, err
		}
		if se != nil {
			out = append(out, *se)
		}
	}
	return out, nil
}

// PurgeSeasons deletes the seasons (and their episodes) not fetched again
// since before, and TMDB's own specials' names (own_specials) too.
func (s *Store) PurgeSeasons(ctx context.Context, before time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM own_specials WHERE fetched_at < ?`, before.Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM catalog_seasons WHERE fetched_at < ?`, before.Unix())
	return err
}
