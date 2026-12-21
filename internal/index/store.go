package index

import (
	"context"

	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	// StampTMDB is store.Store's: taken before the TMDB source (rule 80).
	StampTMDB(ctx context.Context) context.Context
	CatalogCounts(ctx context.Context) (map[string]int, error)
	CatalogState(ctx context.Context) (store.CatalogState, error)
	CatalogUnmatched(ctx context.Context) (map[string]int, error)
	DepartedFiles(ctx context.Context) (map[string]store.Departed, error)
	FixesKeepFiles(ctx context.Context) (bool, error)
	Gone(ctx context.Context) (map[string]string, error)
	HeldElsewhere(ctx context.Context, ids []string, library string, titles []string) (map[string]bool, error)
	IndexFiles(ctx context.Context, library string, title string) (map[string]store.IndexFile, error)
	IndexLibraries(ctx context.Context) ([]string, error)
	IndexTitles(ctx context.Context, library string) ([]string, error)
	IndexedItems(ctx context.Context, ids []string) (map[string]store.IndexedItem, error)
	MatchSeasonOf(ctx context.Context, series string, season int) ([]store.MatchEpisode, bool, error)
	MatchTitleOf(ctx context.Context, kind string, tmdb string) (store.MatchTitle, bool, error)
	MediaLibraries(ctx context.Context) ([]store.MediaLibrary, error)
	RefreshTitleKeys(ctx context.Context) error
	SeriesItems(ctx context.Context, seriesID string) (map[string]store.IndexedItem, error)
	SetCatalogState(ctx context.Context, st store.CatalogState) error
	SetSeasonEnglishNames(ctx context.Context, series string, season int, names map[int]string) error
	WriteIndex(ctx context.Context, w store.IndexWrite) error
	VersionFingerprints(ctx context.Context, versions [][2]string) (map[[2]string]string, error)
}
