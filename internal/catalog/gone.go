package catalog

import (
	"context"
	"errors"
	"strconv"

	"github.com/overfin/server/internal/identify"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// retire handles a library title TMDB no longer has (kind/tmdb old): two
// entries for one film or series merged into the other. It finds the one
// that took over by the old title's own IMDb ID, as its page last gave it
// (one request), never the files' (Jellyfin's or an .nfo's, which may be
// the very title an admin fixed); or else by matching each file again
// without the old ID. It moves the library's items to it: an admin's
// choice only when the old title's IMDb ID names exactly one title (a
// merge doesn't change which film it is), the others each by its own
// match (its doubts kept). Then it moves what people did and asked under
// the old ID (Store.MoveGone), history included. Nobody is told: the log
// says it. Without a sure new ID, the old one is kept as gone, and the
// Identification page says so.
func (a *Titles) retire(ctx context.Context, src TitleSource, kind, old string) error {
	items, err := a.Store.GoneItems(ctx, kind, old)
	if err != nil || len(items) == 0 {
		// Only a paired server's: its own to correct.
		return err
	}
	gone, err := a.Store.Gone(ctx)
	if err != nil {
		return err
	}
	gone[kind+"/"+old] = "" // the folder's tag is the old ID: not to be taken
	now, byIMDb := "", false
	imdb, err := a.Store.TitleIMDb(ctx, kind, old)
	if err != nil {
		return err
	}
	if imdb != "" {
		named, err := a.FindByID(ctx, "imdb", imdb, nil)
		if err != nil {
			return err
		}
		var ids []string
		for _, n := range named {
			if n.Kind == kind {
				ids = append(ids, strconv.Itoa(n.TMDB))
			}
		}
		if len(ids) == 1 && ids[0] != old {
			now, byIMDb = ids[0], true
		}
	}
	at := a.clock()
	// Without it, each file matched again, the old ID set aside; an
	// admin's choice isn't: it usually exists because the names misled.
	matched := map[string]store.Match{}
	if !byIMDb {
		for _, it := range items {
			if it.Overridden {
				continue
			}
			r, err := identify.Match(ctx, src, identify.Files{Kind: it.Kind, Folder: it.FolderName, File: it.FileName,
				RuntimeMs: it.RuntimeMs, Episodes: it.Episodes, Audio: it.Audio, Gone: gone})
			if err != nil {
				return err
			}
			matched[it.ItemID] = matchOf(r)
			if now == "" && r.Sure && r.TMDB != "" && r.TMDB != old {
				now = r.TMDB
			}
		}
	}
	if now == "" {
		a.Logger.Info("catalog: TMDB removed a title, none found to take over", "kind", kind, "tmdb", old)
		return a.Store.SetGone(ctx, kind, old, "", at)
	}
	for _, it := range items {
		switch {
		case it.Overridden && byIMDb:
			err = a.Store.SetOverride(ctx, it.ItemID, now, at)
		case it.Overridden:
			continue
		case byIMDb:
			// The same film under its new ID: as sure, or as doubtful, as
			// its match was.
			m, ok, merr := a.Store.MatchOf(ctx, it.ItemID)
			if merr != nil {
				return merr
			}
			if !ok || m.TMDB != old {
				m = store.Match{Sure: true}
			}
			m.TMDB = now
			err = a.Store.SetMatch(ctx, it.ItemID, m, it.FolderName, it.FileName, at)
		default:
			// Its own match: another title, or the old one's successor
			// but unsure, says so (to check).
			err = a.Store.SetMatch(ctx, it.ItemID, matched[it.ItemID], it.FolderName, it.FileName, at)
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if err := a.Store.MoveGone(ctx, kind, old, now, at); err != nil {
		return err
	}
	a.Logger.Info("catalog: TMDB merged a title into another; moved to it with its history", "kind", kind, "from", old, "to", now)
	a.Wake()
	return nil
}

// retired is FetchTitle's answer to a title TMDB doesn't know
// (any more): retire, its own failures logged rather than returned, so
// the title is left as it is until its next refresh.
func (a *Titles) retired(ctx context.Context, src TitleSource, kind, old string) {
	if err := a.retire(ctx, src, kind, old); err != nil && ctx.Err() == nil && !errors.Is(err, tmdb.ErrUnauthorized) {
		a.Logger.Warn("catalog: moving a title TMDB removed", "kind", kind, "tmdb", old, "err", err)
	}
}
