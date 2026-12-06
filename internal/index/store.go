package index

import (
	"context"
	"time"

	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	CatalogCounts(ctx context.Context) (map[string]int, error)
	CatalogState(ctx context.Context) (store.CatalogState, error)
	CatalogUnmatched(ctx context.Context) (map[string]int, error)
	DeleteCatalog(ctx context.Context, ids []string) error
	DepartedFiles(ctx context.Context) (map[string]store.Departed, error)
	Gone(ctx context.Context) (map[string]string, error)
	IndexFiles(ctx context.Context, library string, title string) (map[string]store.IndexFile, error)
	IndexLibraries(ctx context.Context) ([]string, error)
	IndexTitles(ctx context.Context, library string) ([]string, error)
	IndexedItems(ctx context.Context, ids []string) (map[string]store.IndexedItem, error)
	MatchSeasonOf(ctx context.Context, series string, season int) ([]store.MatchEpisode, bool, error)
	MatchTitleOf(ctx context.Context, kind string, tmdb string) (store.MatchTitle, bool, error)
	MediaLibraries(ctx context.Context) ([]store.MediaLibrary, error)
	PutCatalog(ctx context.Context, items []store.CatalogItem, pass int64) error
	RefreshTitleKeys(ctx context.Context) error
	SeriesItems(ctx context.Context, seriesID string) (map[string]store.IndexedItem, error)
	SetCatalogState(ctx context.Context, st store.CatalogState) error
	SetDeparted(ctx context.Context, left []store.Departed, found []string, now time.Time) error
	SetMatches(ctx context.Context, ms []store.ItemMatch, at time.Time) error
	SetSeasonEnglishNames(ctx context.Context, series string, season int, names map[int]string) error
	SetTitleFiles(ctx context.Context, library string, title string, files []store.IndexFile) error
	VersionFingerprints(ctx context.Context, versions [][2]string) (map[[2]string]string, error)
}
