package catalog

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// noneAgain is how soon an episode TMDB gave no IMDb ID is asked again:
// TMDB often adds it a while after the episode airs.
const noneAgain = 30 * 24 * time.Hour

// EpisodeIMDbSource is TMDB itself, asked for an episode's IMDb ID.
type EpisodeIMDbSource interface {
	EpisodeIMDb(ctx context.Context, seriesID, season, episode int) (string, error)
}

// EpisodeIMDb asks TMDB the IMDb ID of each of the libraries' episodes,
// while the operator has IMDb's data on (rule 115): a season's rating is
// then its own episodes', matched by ID whatever order each site numbers
// them in. TMDB has no way to ask for many episodes at once, so it's one
// request per episode, once, a while apart; asked again only within
// TMDB's six months, like the rest of its data.
type EpisodeIMDb struct {
	Store *store.Store
	// Source is TMDB itself, nil when it isn't reachable; On, whether
	// IMDb's data is on.
	Source func() EpisodeIMDbSource
	On     func(ctx context.Context) (bool, error)
	Logger *slog.Logger
	// Every is how often it looks for episodes to ask; Pause, how long it
	// waits between two, to go easy on TMDB.
	Every, Pause time.Duration
	now          func() time.Time
	// Episodes TMDB failed on lately (not 404), by TMDB ID, and when: left
	// failedFor, so one that always fails at the head of the list doesn't
	// stop every pass before the rest. Once runs alone (Run).
	failedAt map[int]time.Time
}

func (e *EpisodeIMDb) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// Run asks now, then every Every, until ctx ends.
func (e *EpisodeIMDb) Run(ctx context.Context) {
	for {
		if err := e.Once(ctx); err != nil && ctx.Err() == nil {
			e.Logger.Warn("catalog: episodes' IMDb IDs couldn't be asked of TMDB; tried again later", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(e.Every):
		}
	}
}

// Once deletes what's too old to keep, then, while IMDb's data is on
// (read before each episode), asks every episode not asked lately. An episode TMDB fails on is left an
// hour; ten failures in a row stop the pass.
func (e *EpisodeIMDb) Once(ctx context.Context) error {
	if err := e.Store.PurgeEpisodeIMDb(ctx, e.clock().Add(-Kept)); err != nil {
		return err
	}
	on, err := e.On(ctx)
	if err != nil || !on {
		return err
	}
	asked := 0
	defer func() {
		if asked > 0 {
			e.Logger.Info("catalog: episodes' IMDb IDs asked of TMDB", "episodes", asked)
		}
	}()
	if e.failedAt == nil {
		e.failedAt = map[int]time.Time{}
	}
	failed := lately(e.failedAt, e.clock())
	streak := 0
	for {
		src := e.Source()
		if src == nil {
			return nil
		}
		now := e.clock()
		todo, err := e.Store.EpisodesToLink(ctx, now, now.Add(-TitlesFresh), now.Add(-noneAgain), 100+len(failed))
		if err != nil {
			return err
		}
		progress := false
		for _, ep := range todo {
			if failed[ep.TMDBID] {
				continue
			}
			// Switched off meanwhile: nothing more asked (rule 115).
			if on, err := e.On(ctx); err != nil || !on {
				return err
			}
			progress = true
			id, err := strconv.Atoi(ep.Series)
			imdb := ""
			if err == nil {
				imdb, err = src.EpisodeIMDb(ctx, id, ep.Season, ep.Episode)
			}
			switch {
			case errors.Is(err, tmdb.ErrNotFound):
				// TMDB doesn't have it at those numbers any more: kept as
				// none, asked again with the rest of the series' data.
			case errors.Is(err, tmdb.ErrUnauthorized), ctx.Err() != nil:
				return err
			case err != nil:
				failed[ep.TMDBID] = true
				e.failedAt[ep.TMDBID] = e.clock()
				if streak++; streak == 10 {
					return err
				}
				continue
			}
			streak = 0
			if err := e.Store.SetEpisodeIMDb(ctx, ep.Series, ep.TMDBID, imdb, e.clock()); err != nil {
				return err
			}
			asked++
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(e.Pause):
			}
		}
		if !progress {
			return nil
		}
	}
}
