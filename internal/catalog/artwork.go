package catalog

import (
	"context"
	"log/slog"
	"time"

	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// LibraryArtwork keeps the library titles' artwork on disk, ahead of time
// (images.Pipeline.Keep), in the background, at every size served: the
// pictures their pages and cards show, at once, without waiting for TMDB
// or for a size to be made; their collections' too, and Discover's: the
// titles in TMDB's lists, while they're in them. Other titles no library
// has get theirs when first shown.
type LibraryArtwork struct {
	Store  *store.Store
	Images *images.Pipeline
	Logger *slog.Logger
	// Every is how often it looks again: new titles get their artwork
	// then.
	Every time.Duration
}

// Run makes a pass now, then every Every, until ctx ends.
func (k *LibraryArtwork) Run(ctx context.Context) {
	for {
		if err := k.Once(ctx); err != nil && ctx.Err() == nil {
			k.Logger.Error("catalog: keeping the library's artwork failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(k.Every):
		}
	}
}

// Once keeps every library title's artwork, fetched again after
// TitlesFresh, within what TMDB lets Overfin keep (Kept).
func (k *LibraryArtwork) Once(ctx context.Context) error {
	wanted, err := k.wanted(ctx)
	if err != nil {
		return err
	}
	fetched, made, deleted, err := k.Images.Keep(ctx, wanted, time.Now().Add(-TitlesFresh))
	if fetched > 0 || made > 0 || deleted > 0 {
		k.Logger.Info("catalog: the library's artwork kept", "fetched", fetched, "made", made, "deleted", deleted)
	}
	return err
}

// wanted is the artwork to keep: the library titles', the lists' (what
// Discover shows), their collections', and the images admins chose for
// titles.
func (k *LibraryArtwork) wanted(ctx context.Context) ([]images.TMDBRef, error) {
	keys, err := k.Store.LibraryTitleKeys(ctx)
	if err != nil {
		return nil, err
	}
	listed, err := k.Store.ListTitleKeys(ctx)
	if err != nil {
		return nil, err
	}
	keys = append(keys, listed...)
	var wanted []images.TMDBRef
	for start := 0; start < len(keys); start += 500 {
		infos, err := k.Store.TitleInfos(ctx, keys[start:min(start+500, len(keys))], tmdb.Day(time.Now()), "")
		if err != nil {
			return nil, err
		}
		for _, t := range infos {
			if t.Ref.Kind == "episode" {
				// Its series' pictures come with the series.
				wanted = append(wanted, images.TMDBRef{Type: "still", Path: t.Still})
				continue
			}
			wanted = append(wanted, images.TMDBRef{Type: "poster", Path: t.Poster})
			if t.Ref.Kind != "season" {
				wanted = append(wanted, images.TMDBRef{Type: "backdrop", Path: t.Backdrop},
					images.TMDBRef{Type: "logo", Path: t.Logo})
			}
		}
	}
	// The collections the library's films belong to: their page and the
	// Collections page show them as much.
	collections, err := k.Store.Collections(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range collections {
		wanted = append(wanted, images.TMDBRef{Type: "poster", Path: c.Poster}, images.TMDBRef{Type: "backdrop", Path: c.Backdrop})
	}
	// The TMDB images admins chose, in every language.
	edited, err := k.Store.EditedArtwork(ctx)
	if err != nil {
		return nil, err
	}
	for typ, paths := range edited {
		for _, path := range paths {
			wanted = append(wanted, images.TMDBRef{Type: typ, Path: path})
		}
	}
	return wanted, nil
}
