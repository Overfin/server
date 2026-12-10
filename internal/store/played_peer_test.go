package store

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// A series the library has and a paired server holds too is judged by
// the library's episodes, whichever of its two rows the filter reads: once
// all are watched it's only among the watched, before that only among the
// others.
func TestPlayedPeerSeries(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	now := time.Unix(1_000_000, 0)
	s.now = func() time.Time { return now }
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	one, two := 1, 2
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(2), Kind: "series", Name: "Show", SortName: "c", TMDB: "3", LibraryID: "tv"},
		{ID: id(3), Kind: "episode", Name: "E1", SortName: "d", SeriesID: id(2), SeasonNumber: &one, EpisodeNumber: &one, LibraryID: "tv"},
		{ID: id(4), Kind: "episode", Name: "E2", SortName: "e", SeriesID: id(2), SeasonNumber: &one, EpisodeNumber: &two, LibraryID: "tv"},
	}, 1)
	s.RefreshTitleKeys(ctx)
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{3}, 32), "https://a.example.org", "A", nil)
	s.SetPeerState(ctx, p.ID, PeerTheirs, PeerPaired)
	s.SetPeerWants(ctx, p.ID, []PeerLibrary{{ID: "x", Name: "Series", Kind: "series"}})
	s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "series/tmdb/3", Kind: "series", Library: "x"}})
	s.SetTitleDetails(ctx, Title{Kind: "series", TMDB: "3", Name: "Show"}, []byte(`{}`), now)

	_, prof, _ := s.CreateAccount(ctx, "subject-1", owner("1"))
	keys, _ := s.TitleKeys(ctx, []string{id(3), id(4)})
	yes, no := true, false
	list := func(played *bool) ([]string, int) {
		t.Helper()
		ids, err := s.ListCatalog(ctx, ListQuery{Kinds: []string{"series"}, ProfileID: prof.ID, Played: played, Sort: "name", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		n, err := s.CountCatalog(ctx, ListQuery{Kinds: []string{"series"}, ProfileID: prof.ID, Played: played})
		if err != nil {
			t.Fatal(err)
		}
		return ids, n
	}
	// One episode of two watched.
	s.SetPlayed(ctx, prof.ID, map[string]string{keys[id(3)]: id(3)}, true, now)
	if watched, n := list(&yes); len(watched) != 0 || n != 0 {
		t.Errorf("half watched, listed as watched: %v %d", watched, n)
	}
	if unwatched, n := list(&no); len(unwatched) != 1 || n != 1 {
		t.Errorf("half watched, not listed once as unwatched: %v %d", unwatched, n)
	}
	// Both.
	s.SetPlayed(ctx, prof.ID, map[string]string{keys[id(4)]: id(4)}, true, now)
	if watched, n := list(&yes); len(watched) != 1 || n != 1 {
		t.Errorf("watched, not listed once as watched: %v %d", watched, n)
	}
	if unwatched, n := list(&no); len(unwatched) != 0 || n != 0 {
		t.Errorf("watched, listed as unwatched: %v %d", unwatched, n)
	}
}
