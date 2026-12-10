package catalog

import (
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// switchingTitles: the server's TMDB language changes while a title's
// page is being read (its answer is in the old language).
type switchingTitles struct {
	fakeTitles
	st    *store.Store
	done  bool
	calls int
}

func (s *switchingTitles) Title(ctx context.Context, kind string, id int) (*tmdb.Full, error) {
	full, err := s.fakeTitles.Title(ctx, kind, id)
	s.calls++
	if !s.done {
		s.done = true
		if err := s.st.SetTMDBLanguage(ctx, "de"); err != nil {
			panic(err)
		}
	}
	return full, err
}

// The language changes while a title is read: it isn't marked fetched
// with the old language's answer, and it's read again in the new one.
func TestLanguageChangeMidFetch(t *testing.T) {
	st := keeperStore(t)
	ctx := context.Background()
	st.PutCatalog(ctx, []store.CatalogItem{{ID: id(1), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399"}}, 1)
	src := &switchingTitles{st: st}
	k := NewTitles(func() TitleSource { return src }, st, quiet(), time.Hour, 0)
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if src.calls != 2 {
		t.Errorf("series 1399 read %d times, want 2: the old language's answer is kept as fresh", src.calls)
	}
	if pending(t, st, "series/tmdb/1399", time.Now().Add(-TitlesFresh)) {
		t.Error("series 1399 not fetched after its second reading")
	}
}
