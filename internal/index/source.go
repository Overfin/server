package index

import (
	"context"
	"errors"
	"strconv"
	"sync"

	rtmdb "github.com/C0PT3R/reelid/tmdb"
	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/tmdb"
)

// Fetcher fetches a title's page or a season from TMDB and keeps it
// (catalog.Titles), as Overfin's pages would.
type Fetcher interface {
	FetchTitle(ctx context.Context, kind, tmdbID string) error
	FetchSeason(ctx context.Context, seriesID string, n int) error
}

// Searcher is TMDB asked by Overfin's own client: what Overfin doesn't
// keep (searches, IDs from other sources, English names).
type Searcher interface {
	SearchKind(ctx context.Context, kind, query string, year int) ([]tmdb.Found, error)
	FindAll(ctx context.Context, source, id string) ([]tmdb.Named, error)
	EnglishNamesByID(ctx context.Context, seriesID, season int) (map[int]string, error)
}

// Source is TMDB as reelid reads it (its tmdb.Source), answered from what
// Overfin keeps first: a title's page and a season are read from the
// database, and fetched (then kept, for Overfin's pages too) only when
// they aren't there. TMDB is asked directly only for searches and IDs
// from other sources, and, through reelid's own client, for a series'
// other orders (only when its files' numbering doesn't fit TMDB's).
type Source struct {
	Store    Store
	Fetch    Fetcher
	Searcher func() Searcher // nil: no TMDB now
	// OrderSource answers Orders and OrderSeasons; nil: none.
	OrderSource OrderSource
	// english is the seasons (series/season) whose English names TMDB was
	// asked for since Overfin started: one it has none for isn't asked
	// again at each index of the series.
	english sync.Map
}

// OrderSource is TMDB asked for a series' other orders (episode groups).
type OrderSource interface {
	Orders(ctx context.Context, id int) ([]rtmdb.Order, error)
	OrderSeasons(ctx context.Context, order string) ([]rtmdb.OrderSeason, error)
}

var _ rtmdb.Source = (*Source)(nil)

func kindOf(k rtmdb.Kind) string {
	if k == rtmdb.TV {
		return "series"
	}
	return "movie"
}

// Details is a title's page, kept or fetched.
func (s *Source) Details(ctx context.Context, kind rtmdb.Kind, id int) (*rtmdb.Details, error) {
	k, key := kindOf(kind), strconv.Itoa(id)
	t, ok, err := s.Store.MatchTitleOf(ctx, k, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Under the builder's lock: a title TMDB doesn't know isn't
		// retired from here (that matches again, through the same lock).
		// One it answers unusably (another ID, no name) can't be matched
		// to either: the match goes on without it (a hint dropped, the
		// name searched), rather than failing the folder on every pass.
		if err := s.Fetch.FetchTitle(catalog.Matching(ctx), k, key); errors.Is(err, tmdb.ErrNotFound) || errors.Is(err, tmdb.ErrUnusable) {
			return nil, rtmdb.ErrNotFound
		} else if err != nil {
			return nil, err
		}
		if t, ok, err = s.Store.MatchTitleOf(ctx, k, key); err != nil {
			return nil, err
		}
		if !ok {
			return nil, rtmdb.ErrNotFound
		}
	}
	d := &rtmdb.Details{Found: rtmdb.Found{ID: id, Kind: kind, Name: t.Name, OriginalName: t.OriginalName, Year: t.Year,
		Popularity: t.Popularity, Votes: t.Votes, Language: t.Language}, Translations: t.Names, Runtime: t.Runtime, IMDB: t.IMDb}
	for _, se := range t.Seasons {
		d.Seasons = append(d.Seasons, rtmdb.Season{Number: se.Number, Episodes: se.Episodes})
	}
	return d, nil
}

// Season is a season's episodes, kept or fetched; each named in English
// when that's kept (EnsureEnglish), else in the server's language.
func (s *Source) Season(ctx context.Context, id, number int) ([]rtmdb.Episode, error) {
	key := strconv.Itoa(id)
	eps, ok, err := s.Store.MatchSeasonOf(ctx, key, number)
	if err != nil {
		return nil, err
	}
	if !ok {
		if err := s.Fetch.FetchSeason(ctx, key, number); errors.Is(err, tmdb.ErrNotFound) {
			return nil, rtmdb.ErrNotFound
		} else if err != nil {
			return nil, err
		}
		if eps, ok, err = s.Store.MatchSeasonOf(ctx, key, number); err != nil {
			return nil, err
		}
		if !ok {
			return nil, rtmdb.ErrNotFound
		}
	}
	out := make([]rtmdb.Episode, 0, len(eps))
	for _, e := range eps {
		name := e.Name
		if e.NameEn != "" {
			name = e.NameEn
		}
		out = append(out, rtmdb.Episode{ID: e.ID, Number: e.Number, Runtime: e.Runtime, Name: name, AirDate: e.AirDate})
	}
	return out, nil
}

// EnsureEnglish keeps a season's episodes' English names, when the
// server's language isn't English and they aren't kept yet: for a series
// whose files name their episodes in English. One request, once.
func (s *Source) EnsureEnglish(ctx context.Context, series, season int) error {
	key := strconv.Itoa(series)
	eps, ok, err := s.Store.MatchSeasonOf(ctx, key, season)
	if err != nil || !ok || len(eps) == 0 || eps[0].NameEn != "" || s.Searcher == nil {
		return err
	}
	if _, asked := s.english.Load([2]int{series, season}); asked {
		return nil
	}
	ctx = s.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := s.Searcher()
	if src == nil {
		return nil
	}
	names, err := src.EnglishNamesByID(ctx, series, season)
	if err == nil {
		s.english.Store([2]int{series, season}, true)
	}
	if err != nil || len(names) == 0 {
		return err // none: the server's language is English, or TMDB has none
	}
	return s.Store.SetSeasonEnglishNames(ctx, key, season, names)
}

// Search finds titles by name, from TMDB.
func (s *Source) Search(ctx context.Context, kind rtmdb.Kind, query string, year int) ([]rtmdb.Found, error) {
	src := s.searcher()
	if src == nil {
		return nil, nil
	}
	found, err := src.SearchKind(ctx, kindOf(kind), query, year)
	if err != nil {
		return nil, err
	}
	out := make([]rtmdb.Found, 0, len(found))
	for _, f := range found {
		out = append(out, rtmdb.Found{ID: f.TMDBID, Kind: kind, Name: f.Name, OriginalName: f.OriginalName, Year: f.Year,
			Popularity: f.Popularity, Votes: f.Votes, Language: f.Language})
	}
	return out, nil
}

// FindIMDb finds titles by their IMDb ID, from TMDB.
func (s *Source) FindIMDb(ctx context.Context, imdb string) ([]rtmdb.Found, error) {
	src := s.searcher()
	if src == nil {
		return nil, nil
	}
	named, err := src.FindAll(ctx, "imdb", imdb)
	if err != nil {
		return nil, err
	}
	var out []rtmdb.Found
	for _, n := range named {
		if n.Episode != 0 {
			continue
		}
		k := rtmdb.Movie
		if n.Kind == "series" {
			k = rtmdb.TV
		}
		d, err := s.Details(ctx, k, n.TMDB)
		if err != nil {
			continue
		}
		out = append(out, d.Found)
	}
	return out, nil
}

// Orders are a series' other orders.
func (s *Source) Orders(ctx context.Context, id int) ([]rtmdb.Order, error) {
	if s.OrderSource == nil {
		return nil, nil
	}
	return s.OrderSource.Orders(ctx, id)
}

// OrderSeasons are an order's seasons.
func (s *Source) OrderSeasons(ctx context.Context, order string) ([]rtmdb.OrderSeason, error) {
	if s.OrderSource == nil {
		return nil, rtmdb.ErrNotFound
	}
	return s.OrderSource.OrderSeasons(ctx, order)
}

func (s *Source) searcher() Searcher {
	if s.Searcher == nil {
		return nil
	}
	return s.Searcher()
}
