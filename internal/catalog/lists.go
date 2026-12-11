package catalog

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// Lists keeps discovery's lists (trending, popular and upcoming films and
// series) and the titles in them, from TMDB, in
// Overfin's database, so discovery is answered from there, at once, and
// TMDB is asked in the background only.
type Lists struct {
	// Source is where TMDB's data comes from, nil when there's none.
	Source func() tmdb.Source
	Store  *store.Store
	Logger *slog.Logger
	// Every is how often the lists are read again; Depth, how many of
	// TMDB's pages (20 titles each) each list keeps.
	Every time.Duration
	Depth int

	wake chan struct{}
	now  func() time.Time
}

// Kept is how long a title fetched from TMDB stays without
// being fetched again: TMDB's terms allow six months at most.
const Kept = 150 * 24 * time.Hour

// NewLists returns the lists' keeper, reading depth pages per list every
// every.
func NewLists(s func() tmdb.Source, st *store.Store, logger *slog.Logger, every time.Duration, depth int) *Lists {
	return &Lists{Source: s, Store: st, Logger: logger, Every: every, Depth: depth, wake: make(chan struct{}, 1)}
}

func (l *Lists) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// Wake asks for the lists to be read again now, for example right after
// TMDB's token was set.
func (l *Lists) Wake() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Run reads the lists now, then every Every and whenever woken, until ctx
// ends.
func (l *Lists) Run(ctx context.Context) {
	for {
		if err := l.Refresh(ctx); err != nil && ctx.Err() == nil {
			l.Logger.Error("catalog: reading discovery's lists failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-l.wake:
		case <-time.After(l.Every):
		}
	}
}

// Refresh reads every list from TMDB, keeps their titles, and deletes
// those too old to keep.
func (l *Lists) Refresh(ctx context.Context) error {
	if _, err := l.Store.PurgeTitles(ctx, l.clock().Add(-Kept)); err != nil {
		return err
	}
	ctx = l.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	s := l.Source()
	if s == nil {
		return nil
	}
	// One list TMDB fails on doesn't keep the others from being read.
	var errs []error
	for _, list := range tmdb.Lists {
		for _, kind := range []string{"movie", "series"} {
			err := l.read(ctx, s, list, kind)
			if errors.Is(err, tmdb.ErrUnauthorized) || ctx.Err() != nil {
				return err
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (l *Lists) read(ctx context.Context, s tmdb.Source, list, kind string) error {
	at := l.clock()
	var ids []string
	seen := map[string]bool{}
	for page := 1; page <= l.Depth; page++ {
		p, err := s.Discover(ctx, list, kind, page)
		if err != nil {
			return err
		}
		titles := make([]store.Title, 0, len(p.Titles))
		for _, t := range p.Titles {
			st := StoreTitle(t)
			titles = append(titles, st)
			if !seen[st.TMDB] { // a title can move between pages while they're read
				seen[st.TMDB] = true
				ids = append(ids, st.TMDB)
			}
		}
		if err := l.Store.PutTitles(ctx, titles, at); err != nil {
			return err
		}
		if page >= p.TotalPages {
			break
		}
	}
	if list == "trending" || list == "popular" {
		var err error
		if ids, err = crossing(ctx, l.Store, kind, ids); err != nil {
			return err
		}
	}
	return l.Store.SetList(ctx, list, kind, ids)
}

// StoreTitle is a title from TMDB as the catalog keeps it.
func StoreTitle(t tmdb.Title) store.Title {
	return store.Title{Kind: t.Kind, TMDB: strconv.Itoa(t.TMDBID), Name: t.Name, Year: t.Year, Overview: t.Overview,
		Poster: t.Poster, Backdrop: t.Backdrop, ListGenres: t.ListGenres,
		ListLanguage: t.Language, ListVotes: t.Votes}
}

// CrossingVotes is how many TMDB votes a title in a language the server
// doesn't speak needs to enter trending, popular or the picks: below it,
// it's popular mostly where its language is spoken (a streaming service's
// regional series, a local hit), above it, it crossed borders. Measured on
// a server's lists, 2026-11: well-known crossovers had 1,300 and more,
// most local titles under 100.
const CrossingVotes = 500

// crossing is ids without the titles of a language the server doesn't
// speak that lack CrossingVotes (store.Crossing). The server's languages
// are those it offers, by language, region aside (fr-CA is fr).
func crossing(ctx context.Context, st *store.Store, kind string, ids []string) ([]string, error) {
	offered, _, _, err := st.Languages(ctx)
	if err != nil {
		return nil, err
	}
	spoken := make([]string, 0, len(offered))
	for _, tag := range offered {
		base, _, _ := strings.Cut(tag, "-")
		spoken = append(spoken, strings.ToLower(base))
	}
	return st.Crossing(ctx, kind, ids, spoken, CrossingVotes)
}
