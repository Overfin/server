package index

import (
	"context"
	"errors"
	"testing"

	rtmdb "github.com/C0PT3R/reelid/tmdb"
	"github.com/overfin/server/internal/tmdb"
)

type unusableFetch struct{}

func (unusableFetch) FetchTitle(context.Context, string, string) error { return tmdb.ErrUnusable }
func (unusableFetch) FetchSeason(context.Context, string, int) error   { return nil }

// A hint TMDB answers unusably (another ID, a name that cleans to
// nothing) is one the match can't use: not found, so the match goes on
// by name, instead of an error leaving the folder unindexed every pass.
func TestUnusableHintNotFound(t *testing.T) {
	_, st := setup(t)
	s := &Source{Store: st, Fetch: unusableFetch{}}
	if _, err := s.Details(context.Background(), rtmdb.Movie, 42); !errors.Is(err, rtmdb.ErrNotFound) {
		t.Errorf("Details: %v, want not found", err)
	}
}
