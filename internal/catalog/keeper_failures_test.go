package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
	"github.com/overfin/server/internal/tmdb"
)

func keeperStore(t *testing.T) *store.Store {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func pending(t *testing.T, st *store.Store, key string, before time.Time) bool {
	t.Helper()
	todo, err := st.ArtworkToFetch(context.Background(), before, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range todo {
		if x.Key() == key {
			return true
		}
	}
	return false
}

// unusableTitles: films 100..109 always answer ErrUnusable (TMDB answers,
// unusably: "tried again later"); every other film is fine.
type unusableTitles struct {
	fakeTitles
	asked map[int]int
}

func (u *unusableTitles) Title(_ context.Context, kind string, id int) (*tmdb.Full, error) {
	u.asked[id]++
	if id < 200 {
		return nil, tmdb.ErrUnusable
	}
	return &tmdb.Full{Details: tmdb.Details{Title: tmdb.Title{TMDBID: id, Kind: kind, Name: "Film " + strconv.Itoa(id)}}}, nil
}

// Ten titles that always fail, at the head of ArtworkToFetch's order,
// don't stop each pass before the titles behind them: they're left a
// while once failed.
func TestFailingTitlesDontStarveTheRest(t *testing.T) {
	st := keeperStore(t)
	ctx := context.Background()
	var items []store.CatalogItem
	for i := range 10 {
		items = append(items, store.CatalogItem{ID: id(i + 1), Kind: "movie", Name: "Bad", SortName: fmt.Sprintf("b%02d", i), TMDB: strconv.Itoa(100 + i)})
	}
	items = append(items, store.CatalogItem{ID: id(50), Kind: "movie", Name: "Good", SortName: "good", TMDB: "200"})
	st.PutCatalog(ctx, items, 1)
	src := &unusableTitles{asked: map[int]int{}}
	k := NewTitles(func() TitleSource { return src }, st, quiet(), time.Hour, 0)
	for range 3 {
		k.Once(ctx)
	}
	if pending(t, st, "movie/tmdb/200", time.Now().Add(-TitlesFresh)) {
		t.Errorf("movie 200 never fetched after 3 passes (asked %d times); film 100 asked %d times", src.asked[200], src.asked[100])
	}
}

// findFailing: Find always fails (not 404) for one IMDb ID.
type findFailing struct{ fakeTitles }

func (f *findFailing) Find(context.Context, string, string, string) (int, error) {
	return 0, errors.New("tmdb: /find/tt9999999 answered 500")
}

// One find that fails (not a 404) doesn't stop the pass: the titles are
// fetched.
func TestFailingFindDoesntStopThePass(t *testing.T) {
	st := keeperStore(t)
	ctx := context.Background()
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399"},
		{ID: id(2), Kind: "movie", Name: "By IMDb", SortName: "b", IMDb: "tt9999999"},
	}, 1)
	k := NewTitles(func() TitleSource { return &findFailing{} }, st, quiet(), time.Hour, 0)
	for range 3 {
		k.Once(ctx)
	}
	if pending(t, st, "series/tmdb/1399", time.Now().Add(-TitlesFresh)) {
		t.Error("series 1399 never fetched: one failing Find aborts every pass")
	}
}

// Ten picks (titles no library has, on a list) that always fail, at the
// head of PicksToDescribe's order, don't stop each pass before the picks
// behind them: they're left a while once failed, as library titles are.
func TestFailingPicksDontStarveTheRest(t *testing.T) {
	st := keeperStore(t)
	ctx := context.Background()
	var titles []store.Title
	var ids []string
	for _, n := range []int{100, 101, 102, 103, 104, 105, 106, 107, 108, 109, 200} {
		titles = append(titles, store.Title{Kind: "movie", TMDB: strconv.Itoa(n), Name: "Film " + strconv.Itoa(n)})
		ids = append(ids, strconv.Itoa(n))
	}
	if err := st.PutTitles(ctx, titles, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetList(ctx, "recommended", "movie", ids); err != nil {
		t.Fatal(err)
	}
	src := &unusableTitles{asked: map[int]int{}}
	k := NewTitles(func() TitleSource { return src }, st, quiet(), time.Hour, 0)
	for range 3 {
		k.Once(ctx)
	}
	if src.asked[200] == 0 {
		t.Errorf("pick 200 never described after 3 passes; film 100 asked %d times", src.asked[100])
	}
}

// findCounting: Find fails (not 404) for tt0000100..tt0000109, always, and
// finds every other IMDb ID; it counts what it's asked.
type findCounting struct {
	fakeTitles
	asked map[string]int
}

func (f *findCounting) Find(_ context.Context, _, _, external string) (int, error) {
	f.asked[external]++
	if external < "tt0000200" {
		return 0, errors.New("tmdb: /find answered 500")
	}
	return 0, tmdb.ErrNotFound
}

// Ten lookups by IMDb ID that always fail, first in the list, don't stop
// every pass before the rest: they're left a while once failed.
func TestFailingFindsDontStarveTheRest(t *testing.T) {
	st := keeperStore(t)
	ctx := context.Background()
	var items []store.CatalogItem
	for i := range 10 {
		items = append(items, store.CatalogItem{ID: id(i + 1), Kind: "movie", Name: "Bad", SortName: "b", IMDb: fmt.Sprintf("tt%07d", 100+i)})
	}
	items = append(items, store.CatalogItem{ID: id(50), Kind: "movie", Name: "Good", SortName: "g", IMDb: "tt0000200"})
	st.PutCatalog(ctx, items, 1)
	src := &findCounting{asked: map[string]int{}}
	k := NewTitles(func() TitleSource { return src }, st, quiet(), time.Hour, 0)
	for range 3 {
		k.Once(ctx)
	}
	if src.asked["tt0000200"] == 0 {
		t.Errorf("tt0000200 never looked up after 3 passes; tt0000100 %d times", src.asked["tt0000100"])
	}
}
