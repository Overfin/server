package index

import (
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// englishless is TMDB with no English names for a season.
type englishless struct{ asked int }

func (f *englishless) SearchKind(context.Context, string, string, int) ([]tmdb.Found, error) {
	return nil, nil
}
func (f *englishless) FindAll(context.Context, string, string) ([]tmdb.Named, error) { return nil, nil }
func (f *englishless) EnglishNamesByID(context.Context, int, int) (map[int]string, error) {
	f.asked++
	return nil, nil
}

// A season TMDB has no English names for is asked once, not at each
// index of its series.
func TestEnglishNamesAskedOnce(t *testing.T) {
	_, st := setup(t)
	ctx := context.Background()
	if err := st.SetSeason(ctx, "7", store.Season{Number: 1, Episodes: []store.Episode{{ID: 70, Number: 1, Name: "Un"}}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &englishless{}
	s := &Source{Store: st, Searcher: func() Searcher { return f }}
	for range 3 {
		if err := s.EnsureEnglish(ctx, 7, 1); err != nil {
			t.Fatal(err)
		}
	}
	if f.asked != 1 {
		t.Errorf("TMDB asked %d times", f.asked)
	}
}
