package catalog

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
	"github.com/overfin/server/internal/tmdb"
)

// TMDB's discover/tv knows only series genres: 10765, not 878.
type jointOnlyGenres struct{ fakePicks }

func (f *jointOnlyGenres) ByGenre(_ context.Context, kind string, genre, page int) (*tmdb.Page, error) {
	p := &tmdb.Page{Page: page, TotalPages: 1}
	if kind == "series" && genre == 10765 {
		p.Titles = []tmdb.Title{{TMDBID: 555, Kind: "series", Name: "SF series", ListGenres: []int{10765}}}
	}
	return p, nil
}

// An account liking Science Fiction (878, a film genre, as the site sends
// it) gets series too: TMDB files them under Sci-Fi & Fantasy (10765).
func TestLikedSeriesInJointGenre(t *testing.T) {
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	acct, _, err := st.CreateAccount(ctx, "subject-1", store.NewOwner{Name: "Me"})
	if err != nil {
		t.Fatal(err)
	}
	st.SetTastesAsked(ctx, true)
	// What the site sends now: the film genre (ChosenGenres), Science Fiction.
	st.SetAccountTastes(ctx, acct.ID, store.Tastes{Genres: []int{878}}, time.Now())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	src := &jointOnlyGenres{}
	NewPicks(func() PickSource { return src }, st, logger, time.Hour, 0).Refresh(ctx)
	series, _ := st.ListTitles(ctx, "liked", "series", "", nil, 0, 10)
	if len(series) != 1 {
		t.Errorf("liked series for an account liking Science Fiction: %+v", series)
	}
}
