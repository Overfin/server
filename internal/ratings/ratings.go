// Package ratings keeps Overfin's content ratings, from TMDB: each
// country's scales of certifications, and the certifications of every
// title in the library or in discovery, in Overfin's database, refreshed
// in the background. Kids profiles are held to them (SECURITY.md rule 41).
//
// TMDB's data comes from TMDB itself, with the operator's own token (no
// key is shipped: SECURITY.md rule 80).
package ratings

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// Source is where TMDB's certifications come from.
type Source interface {
	// Scales returns the scales for films ("movie") or series ("series"),
	// by country.
	Scales(ctx context.Context, kind string) (map[string][]store.RatingLevel, error)
	// Release returns a title's certifications, by country, and when it
	// came out; ErrUnknown when TMDB doesn't know the title.
	Release(ctx context.Context, kind string, tmdbID int) (*tmdb.Release, error)
}

// ErrUnknown: TMDB doesn't know the title.
var ErrUnknown = errors.New("ratings: unknown title")

// TMDB is TMDB's data, as a Source.
type TMDB struct{ Source tmdb.Source }

func (t TMDB) Scales(ctx context.Context, kind string) (map[string][]store.RatingLevel, error) {
	raw, err := t.Source.Certifications(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]store.RatingLevel, len(raw))
	for country, levels := range raw {
		for _, l := range levels {
			out[country] = append(out[country], store.RatingLevel{Certification: l.Certification, Meaning: l.Meaning, Position: l.Order})
		}
	}
	return out, nil
}

func (t TMDB) Release(ctx context.Context, kind string, tmdbID int) (*tmdb.Release, error) {
	r, err := t.Source.Release(ctx, kind, tmdbID)
	if errors.Is(err, tmdb.ErrNotFound) {
		return nil, ErrUnknown
	}
	return r, err
}

// Keeper fetches scales and titles' certifications in the background.
type Keeper struct {
	// Source is the current source, nil when there's none.
	Source func() Source
	Store  Store
	Logger *slog.Logger
	// Every is how often it looks for titles to fetch; Pause, how long it
	// waits between two titles, to go easy on TMDB.
	Every time.Duration
	Pause time.Duration

	wake chan struct{}
	now  func() time.Time
	// Titles TMDB failed on lately (not "unknown"), and when: left
	// failedFor, so ten that always fail at the head of the list don't
	// stop every pass before the rest. Once runs alone (Run).
	failedAt map[store.RatedTitle]time.Time
}

// failedFor is how long a title TMDB failed on is left.
const failedFor = time.Hour

// Kept is how long certifications stay without being fetched again: TMDB's
// terms allow six months at most. They're fetched again after Fresh.
const (
	Kept  = 150 * 24 * time.Hour
	Fresh = 120 * 24 * time.Hour
	// Pending is how soon a title that can't be watched at home yet is
	// fetched again, for its release.
	Pending = 7 * 24 * time.Hour
)

// NewKeeper returns the keeper.
func NewKeeper(source func() Source, st Store, logger *slog.Logger, every, pause time.Duration) *Keeper {
	return &Keeper{Source: source, Store: st, Logger: logger, Every: every, Pause: pause, wake: make(chan struct{}, 1)}
}

func (k *Keeper) clock() time.Time {
	if k.now != nil {
		return k.now()
	}
	return time.Now()
}

// Wake asks for a pass now, for example right after TMDB's token was set.
func (k *Keeper) Wake() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// Run makes a pass now, then every Every and whenever woken, until ctx
// ends.
func (k *Keeper) Run(ctx context.Context) {
	for {
		if err := k.Once(ctx); err != nil && ctx.Err() == nil {
			k.Logger.Error("ratings: fetching certifications failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
		case <-time.After(k.Every):
		}
	}
}

// Once deletes what's too old to keep, fetches the scales, then every
// title not fetched for a while.
func (k *Keeper) Once(ctx context.Context) error {
	if err := k.Store.PurgeRatings(ctx, k.clock().Add(-Kept)); err != nil {
		return err
	}
	ctx = k.Store.StampTMDB(ctx) // before the source: rule 80, tmdbstamp.go
	src := k.Source()
	if src == nil {
		return nil
	}
	for _, kind := range []string{"movie", "series"} {
		scales, err := src.Scales(ctx, kind)
		if err != nil {
			return err
		}
		if err := k.Store.SetRatingScales(ctx, kind, scales); err != nil {
			return err
		}
	}
	fetched := 0
	defer func() {
		if fetched > 0 {
			k.Logger.Info("ratings: titles' certifications fetched", "titles", fetched)
		}
	}()
	// A title TMDB fails on is left an hour, and the others go on; ten
	// failures in a row mean TMDB itself is unwell, and the pass stops
	// there.
	if k.failedAt == nil {
		k.failedAt = map[store.RatedTitle]time.Time{}
	}
	failed := map[store.RatedTitle]bool{}
	for t, at := range k.failedAt {
		if k.clock().Sub(at) < failedFor {
			failed[t] = true
		} else {
			delete(k.failedAt, t)
		}
	}
	var lastErr error
	for streak := 0; ; {
		now := k.clock()
		todo, err := k.Store.TitlesToRate(ctx, now.Add(-Fresh), now.Add(-Pending), now.UTC().Format("2006-01-02"), 100+len(failed))
		if err != nil {
			return err
		}
		progress := false
		for _, t := range todo {
			if failed[t] {
				continue
			}
			// TMDB removed meanwhile: its data was just deleted, and none is
			// written back.
			if k.Source() == nil {
				return nil
			}
			progress = true
			// A title TMDB doesn't know has no certification: it's kept as
			// such (hidden from kids), and not asked for again until later.
			r := &tmdb.Release{}
			if id, err := strconv.Atoi(t.TMDB); err == nil {
				got, err := src.Release(ctx, t.Kind, id)
				switch {
				case errors.Is(err, tmdb.ErrUnauthorized), ctx.Err() != nil:
					return err
				case errors.Is(err, ErrUnknown):
				case err != nil:
					failed[t], lastErr = true, err
					k.failedAt[t] = k.clock()
					if streak++; streak == 10 {
						return err
					}
					continue
				default:
					r = got
				}
			}
			streak = 0
			if err := k.Store.SetTitleRatings(ctx, t, r.Ratings, r.Released, r.AtHome, k.clock()); err != nil {
				return err
			}
			fetched++
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(k.Pause):
			}
		}
		if !progress {
			if len(failed) > 0 {
				k.Logger.Warn("ratings: some titles couldn't be fetched; tried again next time", "titles", len(failed), "err", lastErr)
			}
			return nil
		}
	}
}
