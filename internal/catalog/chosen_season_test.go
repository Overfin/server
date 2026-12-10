package catalog

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

func chosenStore(t *testing.T) *store.Store {
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func chosenSeason(n int, ids ...int) store.Season {
	se := store.Season{Number: n, Name: "N", AirDate: "2000-01-01"}
	for i, id := range ids {
		se.Episodes = append(se.Episodes, store.Episode{ID: id, Number: i + 1, Name: "E", AirDate: "2000-01-01"})
	}
	return se
}

// A chosen order puts library episodes in a season no season item has: it
// shows wherever its episodes do (a limited profile, the library-only switch).
func TestChosenOrderSeasonVisible(t *testing.T) {
	ctx := context.Background()
	st := chosenStore(t)
	id := func(c byte) string { return string(bytes.Repeat([]byte{c}, 32)) }
	n := func(i int) *int { return &i }
	lib := "f1000000000000000000000000000000"
	if err := st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id('a'), Kind: "series", Name: "S", SortName: "s", TMDB: "7", LibraryID: lib},
		{ID: id('b'), Kind: "season", Name: "S1", SortName: "s1", SeriesID: id('a'), SeasonNumber: n(1), LibraryID: lib},
		{ID: id('c'), Kind: "episode", Name: "E", SortName: "e", SeriesID: id('a'), SeasonNumber: n(1), EpisodeNumber: n(1), LibraryID: lib},
		{ID: id('d'), Kind: "episode", Name: "E", SortName: "e", SeriesID: id('a'), SeasonNumber: n(1), EpisodeNumber: n(2), LibraryID: lib},
		{ID: id('e'), Kind: "episode", Name: "E", SortName: "e", SeriesID: id('a'), SeasonNumber: n(1), EpisodeNumber: n(3), LibraryID: lib},
	}, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
	now := time.Now()
	own := []store.Season{chosenSeason(1, 101, 102, 103)}
	for _, se := range own {
		if err := st.SetSeason(ctx, "7", se, now); err != nil {
			t.Fatal(err)
		}
	}
	st.PutTitles(ctx, []store.Title{{Kind: "series", TMDB: "7", Name: "S"}}, now)
	if err := st.ArrangeSeries(ctx, "7", "abc", "DVD", []store.Season{chosenSeason(1, 101), chosenSeason(2, 102, 103)}, own, now); err != nil {
		t.Fatal(err)
	}
	keys := []string{"series/tmdb/7/s1", "series/tmdb/7/s2", "series/tmdb/7/e102"}
	nums, _ := st.SeriesSeasons(ctx, store.TitleRef{Kind: "series", Source: "tmdb", ID: "7"}, nil, false)
	t.Logf("seasons listed: %v", nums)
	judge := func(name string, a *store.Access) {
		infos, err := st.TitleInfos(ctx, keys, "2030-01-01", "")
		if err != nil {
			t.Fatal(err)
		}
		var ts []*store.TitleInfo
		for _, k := range keys {
			ts = append(ts, infos[k])
		}
		out, _, err := Visibility(ctx, st, a, ts, false, "2030-01-01")
		if err != nil {
			t.Fatal(err)
		}
		for i, k := range keys {
			t.Logf("%s: %s items=%v have=%d visible=%v", name, k, ts[i].Items, ts[i].Have, out[i])
		}
		if out[2] && !out[1] {
			t.Errorf("%s: episode e102 visible, its season s2 (have %d) refused", name, ts[1].Have)
		}
	}
	judge("library-limited", &store.Access{Libraries: []string{lib}})
	st.SetTitlesShown(ctx, "library")
	judge("library-only, unrestricted", nil)
}
