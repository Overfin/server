package catalog

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// PickSource is where the picks' lists come from: TMDB itself.
type PickSource interface {
	// Recommendations are TMDB's titles like a film or a series.
	Recommendations(ctx context.Context, kind string, tmdbID int) (*tmdb.Page, error)
	// ByGenre is one page of a kind's titles in a genre, the most popular
	// first.
	ByGenre(ctx context.Context, kind string, genre, page int) (*tmdb.Page, error)
	// Providers, Streaming and OutAtHome are what's out in a country: the
	// streaming services there, the titles they have, and the films
	// released at home there.
	Providers(ctx context.Context, kind, country string, n int) ([]int, error)
	Streaming(ctx context.Context, kind, country string, providers []int, since time.Time, page int) (*tmdb.Page, error)
	OutAtHome(ctx context.Context, country string, since time.Time, page int) (*tmdb.Page, error)
}

// Picks keeps the lists of titles Overfin may suggest (store.PickLists):
// "recommended", those like what people here watch and like; "liked",
// those in the genres accounts said they like; and "regional", what's out
// in the server's country (its ratings country): recent titles on its
// streaming services, foreign ones too, and films just released at home
// there. TMDB knows what's out where, not what people watch where: it has
// one popularity, worldwide, so the order is the valuation's, made from
// what people here watch, like and wish for. The titles keeper fetches
// their pages, and the valuation values those the libraries lack.
type Picks struct {
	Source func() PickSource
	Store  *store.Store
	Logger *slog.Logger
	// Every is how often the lists are made again; Pause, how long it waits
	// between two requests.
	Every time.Duration
	Pause time.Duration

	now func() time.Time
}

const (
	// pickSeeds is how many of the titles people here watch the most have
	// their look-alikes picked; pickGenres, how many of the genres
	// accounts like the most are read, pickGenrePages pages each.
	pickSeeds      = 25
	pickGenres     = 5
	pickGenrePages = 2
	// seedsSince is how far back what people watched counts.
	seedsSince = 183 * 24 * time.Hour
	// What's out in the country: titles out within streamingSince on its
	// regionProviders most shown streaming services, films released at
	// home within homeSince, regionPages pages each.
	streamingSince  = 365 * 24 * time.Hour
	homeSince       = 90 * 24 * time.Hour
	regionProviders = 15
	regionPages     = 3
)

// NewPicks returns the picks' keeper.
func NewPicks(source func() PickSource, st *store.Store, logger *slog.Logger, every, pause time.Duration) *Picks {
	return &Picks{Source: source, Store: st, Logger: logger, Every: every, Pause: pause}
}

func (k *Picks) clock() time.Time {
	if k.now != nil {
		return k.now()
	}
	return time.Now()
}

// Run makes the lists now, then every Every, until ctx ends. Without TMDB,
// it looks again every hour.
func (k *Picks) Run(ctx context.Context) {
	for {
		wait := k.Every
		if k.Source() == nil {
			wait = min(wait, time.Hour)
		} else if err := k.Refresh(ctx); err != nil && ctx.Err() == nil {
			k.Logger.Error("catalog: making the picks' lists failed", "err", err)
			wait = min(wait, time.Hour)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Refresh makes the lists again. One TMDB fails on doesn't keep the
// others from being made.
func (k *Picks) Refresh(ctx context.Context) error {
	ctx = k.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := k.Source()
	if src == nil {
		return nil
	}
	var errs []error
	for _, list := range []func(context.Context, PickSource) error{k.recommended, k.liked, k.regional} {
		err := list(ctx, src)
		if errors.Is(err, tmdb.ErrUnauthorized) || ctx.Err() != nil {
			return err
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (k *Picks) regional(ctx context.Context, src PickSource) error {
	country, err := k.Store.RatingsCountry(ctx)
	if err != nil {
		return err
	}
	l := newList()
	// No ratings country (none chosen, none from the server's region): no
	// region to ask TMDB for, and the list is empty.
	if country == "" {
		return k.save(ctx, "regional", l)
	}
	now := k.clock()
	read := func(kind string, fetch func(page int) (*tmdb.Page, error)) error {
		for page := 1; page <= regionPages; page++ {
			p, err := fetch(page)
			if err != nil {
				return err
			}
			if err := k.add(ctx, l, kind, p); err != nil {
				return err
			}
			if err := k.pause(ctx); err != nil {
				return err
			}
			if page >= p.TotalPages {
				break
			}
		}
		return nil
	}
	for _, kind := range []string{"movie", "series"} {
		providers, err := src.Providers(ctx, kind, country, regionProviders)
		if err != nil {
			return err
		}
		if len(providers) == 0 {
			continue
		}
		if err := read(kind, func(page int) (*tmdb.Page, error) {
			return src.Streaming(ctx, kind, country, providers, now.Add(-streamingSince), page)
		}); err != nil {
			return err
		}
	}
	if err := read("movie", func(page int) (*tmdb.Page, error) { return src.OutAtHome(ctx, country, now.Add(-homeSince), page) }); err != nil {
		return err
	}
	return k.save(ctx, "regional", l)
}

// pickList collects a list's titles by kind, each once, in the order seen.
type pickList struct {
	ids  map[string][]string
	seen map[string]bool
}

func newList() *pickList { return &pickList{ids: map[string][]string{}, seen: map[string]bool{}} }

// add keeps a page's titles and adds them to the list.
func (k *Picks) add(ctx context.Context, l *pickList, kind string, p *tmdb.Page) error {
	titles := make([]store.Title, 0, len(p.Titles))
	for _, t := range p.Titles {
		st := StoreTitle(t)
		titles = append(titles, st)
		if !l.seen[kind+"/"+st.TMDB] {
			l.seen[kind+"/"+st.TMDB] = true
			l.ids[kind] = append(l.ids[kind], st.TMDB)
		}
	}
	return k.Store.PutTitles(ctx, titles, k.clock())
}

func (k *Picks) save(ctx context.Context, name string, l *pickList) error {
	for _, kind := range []string{"movie", "series"} {
		ids, err := crossing(ctx, k.Store, kind, l.ids[kind])
		if err != nil {
			return err
		}
		if err := k.Store.SetList(ctx, name, kind, ids); err != nil {
			return err
		}
	}
	return nil
}

func (k *Picks) recommended(ctx context.Context, src PickSource) error {
	seeds, err := k.Store.PickSeeds(ctx, k.clock().Add(-seedsSince), pickSeeds)
	if err != nil {
		return err
	}
	l := newList()
	// A seed TMDB fails on is passed over; ten in a row, or all of them,
	// TMDB is unwell, and the list is left as it is.
	streak, answered := 0, 0
	var failed error
	for _, r := range seeds {
		id, err := strconv.Atoi(r.ID)
		if err != nil {
			continue
		}
		p, err := src.Recommendations(ctx, r.Kind, id)
		switch {
		case errors.Is(err, tmdb.ErrNotFound):
			continue
		case errors.Is(err, tmdb.ErrUnauthorized), ctx.Err() != nil:
			return err
		case err != nil:
			failed = err
			if streak++; streak == 10 {
				return err
			}
			continue
		}
		streak = 0
		answered++
		if err := k.add(ctx, l, r.Kind, p); err != nil {
			return err
		}
		if err := k.pause(ctx); err != nil {
			return err
		}
	}
	if failed != nil && answered == 0 {
		return failed
	}
	return k.save(ctx, "recommended", l)
}

func (k *Picks) liked(ctx context.Context, src PickSource) error {
	l := newList()
	asked, err := k.Store.TastesAsked(ctx)
	if err != nil {
		return err
	}
	if !asked {
		return k.save(ctx, "liked", l) // what accounts said goes unused
	}
	tastes, err := k.Store.AllTastes(ctx)
	if err != nil {
		return err
	}
	votes := map[int]int{} // genre → accounts that like it
	// As people choose them (a joint series genre chosen before as its film
	// genres), so the same liking isn't counted apart.
	for _, t := range tastes {
		for _, g := range t.ChosenGenres() {
			votes[g]++
		}
	}
	genres := make([]int, 0, len(votes))
	for g := range votes {
		genres = append(genres, g)
	}
	sort.Slice(genres, func(i, j int) bool {
		if votes[genres[i]] != votes[genres[j]] {
			return votes[genres[i]] > votes[genres[j]]
		}
		return genres[i] < genres[j]
	})
	fetched := map[string]bool{}
	for _, g := range genres[:min(pickGenres, len(genres))] {
		// TMDB numbers some genres for films only, others for series only,
		// and files series of some film genres under a joint one (science
		// fiction's under Sci-Fi & Fantasy): asking both kinds, each in its
		// own numbering, finds whichever it is.
		for _, kind := range []string{"movie", "series"} {
			genre := g
			if kind == "series" {
				genre = store.SeriesGenre(g)
			}
			if key := kind + strconv.Itoa(genre); fetched[key] {
				continue // Action and Adventure are one for series
			} else {
				fetched[key] = true
			}
			for page := 1; page <= pickGenrePages; page++ {
				p, err := src.ByGenre(ctx, kind, genre, page)
				if err != nil {
					return err
				}
				if err := k.add(ctx, l, kind, p); err != nil {
					return err
				}
				if err := k.pause(ctx); err != nil {
					return err
				}
				if page >= p.TotalPages {
					break
				}
			}
		}
	}
	return k.save(ctx, "liked", l)
}

func (k *Picks) pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(k.Pause):
		return nil
	}
}
