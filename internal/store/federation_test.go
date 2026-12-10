package store

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
)

// What we offer and want is per peer, replaced whole, and goes with it.
func TestPeerSharing(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{3}, 32), "https://a.example.org", "A", nil)
	if err := s.SetPeerOffers(ctx, p.ID, []string{"lib2", "lib1", "lib1"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.PeerOffers(ctx, p.ID); len(got) != 2 || got[0] != "lib1" {
		t.Fatalf("offers: %v", got)
	}
	s.SetPeerOffers(ctx, p.ID, []string{"lib3"})
	if got, _ := s.PeerOffers(ctx, p.ID); len(got) != 1 || got[0] != "lib3" {
		t.Fatalf("offers replaced: %v", got)
	}
	if err := s.SetPeerWants(ctx, p.ID, []PeerLibrary{{ID: "x", Name: "Films", Kind: "movies"}}); err != nil {
		t.Fatal(err)
	}
	wanted := func() []string {
		var out []string
		rows, _ := s.read.QueryContext(ctx, `SELECT name FROM peer_wants WHERE peer_id = ?`, p.ID)
		for rows.Next() {
			var n string
			rows.Scan(&n)
			out = append(out, n)
		}
		rows.Close()
		return out
	}
	if got := wanted(); len(got) != 1 || got[0] != "Films" {
		t.Fatalf("wants: %v", got)
	}
	// Unticked, then ticked again: its menu entry has the same ID (the
	// categories that name it still do).
	menuID := func() string {
		var id string
		s.db.QueryRowContext(ctx, `SELECT menu_id FROM peer_wants WHERE peer_id = ? AND library_id = 'x'`, p.ID).Scan(&id)
		return id
	}
	first := menuID()
	s.SetPeerWants(ctx, p.ID, nil)
	s.SetPeerWants(ctx, p.ID, []PeerLibrary{{ID: "x", Name: "Films", Kind: "movies"}})
	if again := menuID(); first == "" || again != first {
		t.Errorf("menu ID wanted again: %q, was %q", again, first)
	}
	s.DeletePeer(ctx, p.ID)
	if got, _ := s.PeerOffers(ctx, p.ID); len(got) != 0 {
		t.Fatalf("offers outlived the peer: %v", got)
	}
	if got := wanted(); len(got) != 0 {
		t.Fatalf("wants outlived the peer: %v", got)
	}
}

// A library's identified titles, each once, in pages; a peer's titles
// replaced whole and counted.
func TestPeerTitles(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	s.PutCatalog(ctx, []CatalogItem{
		{ID: "00000000000000000000000000000001", Kind: "movie", Name: "Heat", SortName: "heat", TMDB: "949", LibraryID: "films",
			AudioTags: []string{"en"}},
		{ID: "00000000000000000000000000000002", Kind: "movie", Name: "Heat (4K)", SortName: "heat", TMDB: "949", LibraryID: "films4k",
			AudioTags: []string{"en", "fr-CA"}, SubtitleTags: []string{"fr"}},
		{ID: "00000000000000000000000000000003", Kind: "movie", Name: "Home", SortName: "home", LibraryID: "films"},
		{ID: "00000000000000000000000000000004", Kind: "movie", Name: "Alien", SortName: "alien", TMDB: "348", LibraryID: "other"},
		{ID: "00000000000000000000000000000005", Kind: "movie", Name: "Up", SortName: "up", TMDB: "14160", LibraryID: "films"},
	}, 1)
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	// Heat's two files, as the copy index read them.
	for n, langs := range map[int][2][]string{1: {{"en"}}, 2: {{"en", "fr-CA"}, {"fr"}}} {
		item := fmt.Sprintf("%032x", n)
		c := wire.Copy{DurationMs: 60_000, MediaType: "video/matroska", Size: 1000}
		for i, l := range langs[0] {
			c.AudioTracks = append(c.AudioTracks, wire.CopyAudio{ID: fmt.Sprintf("a%d", i+1), Codec: "aac", Channels: 2, Language: l})
		}
		for _, l := range langs[1] {
			c.SubtitleTracks = append(c.SubtitleTracks, wire.CopySubtitle{ID: "s9", Format: "subrip", Language: l})
		}
		if err := s.PutCopy(ctx, IndexedCopy{CopyID: fmt.Sprintf("v%026d", n), ItemID: item, SourceID: item,
			Fingerprint: "x1-" + item, ETag: fmt.Sprintf("etag%018d", n), Size: 1000, Parts: 1, Facts: c,
			Streams: map[string]int{"a1": 1, "a2": 2, "s9": 9}}); err != nil {
			t.Fatal(err)
		}
	}
	cat := MSFPCatalog{S: s}
	page, err := cat.Titles(ctx, []string{"films", "films4k"}, "", 1)
	if err != nil || len(page.Titles) != 1 || page.Titles[0].Common().Key != "movie/tmdb/14160" || !page.More ||
		!slices.Equal(page.Titles[0].Common().Libraries, []string{"films"}) {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	page, _ = cat.Titles(ctx, []string{"films", "films4k"}, "movie/tmdb/14160", 10)
	// Heat is in both: both libraries given, the engine picks.
	if len(page.Titles) != 1 || page.Titles[0].Common().Key != "movie/tmdb/949" ||
		!slices.Equal(page.Titles[0].Common().Libraries, []string{"films", "films4k"}) || page.More {
		t.Fatalf("second page (Heat once, the unidentified file and the other library left out): %+v", page)
	}
	// Its languages: both copies'.
	t.Run("own copies' languages", func(t *testing.T) {
		heat := page.Titles[0].(*msfp.VideoTitle)
		if a, s := heat.AudioLanguages(), heat.SubtitleLanguages(); len(a) != 2 || a[0] != "en" || a[1] != "fr-CA" || len(s) != 1 || s[0] != "fr" {
			t.Fatalf("languages: %v %v", a, s)
		}
		if only, _ := cat.Titles(ctx, []string{"films"}, "movie/tmdb/14160", 10); len(only.Titles[0].(*msfp.VideoTitle).AudioLanguages()) != 1 {
			t.Fatalf("languages from a library not asked for: %+v", only)
		}
	})
	if got, _ := cat.Titles(ctx, nil, "", 10); len(got.Titles) != 0 {
		t.Fatalf("no library: %+v", got)
	}
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{3}, 32), "https://a.example.org", "A", nil)
	if err := s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "movie/tmdb/1", Kind: "movie", Library: "x", Audio: []string{"fr-CA"}}, {Key: "series/tmdb/2", Kind: "series", Library: "x"}, {Key: "series/tmdb/2/s1", Kind: "season", Library: "x"}}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.PeerTitleCounts(ctx); n[p.ID] != 2 {
		t.Fatalf("counts: %v", n)
	}
	s.SetPeerTitles(ctx, p.ID, nil)
	if n, _ := s.PeerTitleCounts(ctx); n[p.ID] != 0 {
		t.Fatalf("not replaced: %v", n)
	}

	// Page by page: a reading cut short keeps what was known, with what it
	// added; a whole one leaves out what it didn't see.
	films := func(from, to int) []PeerTitle {
		var out []PeerTitle
		for i := from; i < to; i++ {
			out = append(out, PeerTitle{Key: fmt.Sprintf("movie/tmdb/%d", i), Kind: "movie", Library: "x"})
		}
		return out
	}
	first := PeerReading()
	s.PutPeerTitles(ctx, p.ID, first, films(1, 6))
	s.PutPeerTitles(ctx, p.ID, first, films(6, 11))
	s.EndPeerTitles(ctx, p.ID, first)
	cut := PeerReading()
	s.PutPeerTitles(ctx, p.ID, cut, films(20, 22))
	if n, _ := s.PeerTitleCounts(ctx); n[p.ID] != 12 {
		t.Fatalf("cut short: %v", n)
	}
	whole := PeerReading()
	s.PutPeerTitles(ctx, p.ID, whole, films(3, 5))
	s.PutPeerTitles(ctx, p.ID, whole, films(21, 22))
	s.EndPeerTitles(ctx, p.ID, whole)
	if n, _ := s.PeerTitleCounts(ctx); n[p.ID] != 3 {
		t.Fatalf("whole: %v", n)
	}
	// An earlier reading writing late never makes a title look unseen by
	// a later one.
	earlier, later := PeerReading(), PeerReading()
	s.PutPeerTitles(ctx, p.ID, later, films(3, 5))
	s.PutPeerTitles(ctx, p.ID, earlier, films(3, 5))
	s.EndPeerTitles(ctx, p.ID, later)
	if n, _ := s.PeerTitleCounts(ctx); n[p.ID] != 2 {
		t.Fatalf("an earlier reading late: %v", n)
	}
}

// TMDB's data is kept for what paired servers hold too: a series with the
// seasons they have; nothing of a server not paired.
func TestHeldTitles(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{3}, 32), "https://a.example.org", "A", nil)
	s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "series/tmdb/1399", Kind: "series", Library: "x"},
		{Key: "series/tmdb/1399/s1", Kind: "season", Library: "x"}, {Key: "series/tmdb/1399/s3", Kind: "season", Library: "x"},
		{Key: "movie/tmdb/949", Kind: "movie", Library: "x"}, {Key: "series/tvdb/5", Kind: "series", Library: "x"}})
	if got, _ := s.ArtworkToFetch(ctx, time.Now(), 10); len(got) != 0 {
		t.Fatalf("a server not paired yet: %+v", got)
	}
	s.SetPeerState(ctx, p.ID, PeerTheirs, PeerPaired)
	got, err := s.ArtworkToFetch(ctx, time.Now(), 10)
	if err != nil || len(got) != 2 {
		t.Fatalf("artwork: %+v, %v", got, err)
	}
	for _, a := range got {
		if a.Kind == "series" && (a.TMDB != "1399" || len(a.Seasons) != 2 || a.Seasons[0]+a.Seasons[1] != 4) {
			t.Fatalf("series: %+v", a)
		}
		if a.Kind == "movie" && a.TMDB != "949" {
			t.Fatalf("film: %+v", a)
		}
	}
	if got, _ := s.TextsToFetch(ctx, "fr", time.Now(), 10); len(got) != 2 {
		t.Fatalf("texts: %+v", got)
	}
	if got, _ := s.TitlesToRate(ctx, time.Now(), time.Now(), "2026-11-10", 10); len(got) != 2 {
		t.Fatalf("ratings: %+v", got)
	}
}

// What a paired server holds for us counts as held: its copies are Peers,
// its episodes count in its series' and seasons' (once each, with ours),
// a specials season's in its own only; a server not paired counts none.
func TestHeldByPeers(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	one := 1
	s.PutCatalog(ctx, []CatalogItem{
		{ID: "00000000000000000000000000000001", Kind: "series", Name: "S", SortName: "s", TMDB: "2", LibraryID: "tv"},
		{ID: "00000000000000000000000000000002", Kind: "episode", Name: "E1", SortName: "e1", LibraryID: "tv",
			SeriesID: "00000000000000000000000000000001", SeasonNumber: &one, EpisodeNumber: &one},
	}, 1)
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{3}, 32), "https://a.example.org", "A", nil)
	s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "movie/tmdb/1", Kind: "movie", Library: "x"},
		{Key: "series/tmdb/2", Kind: "series", Library: "x"}, {Key: "series/tmdb/2/s1", Kind: "season", Library: "x"},
		{Key: "series/tmdb/2/s1/e1", Kind: "episode", Library: "x"}, {Key: "series/tmdb/2/s1/e2", Kind: "episode", Library: "x"},
		{Key: "series/tmdb/2/s0/e1", Kind: "episode", Library: "x"}, {Key: "series/tmdb/2/e777", Kind: "episode", Library: "x"}})
	keys := []string{"movie/tmdb/1", "series/tmdb/2", "series/tmdb/2/s1", "series/tmdb/2/s0"}
	read := func() map[string]*TitleInfo {
		t.Helper()
		got, err := s.TitleInfos(ctx, keys, "2030-01-01", "")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(); len(got["movie/tmdb/1"].Peers) != 0 || got["series/tmdb/2"].Have != 1 {
		t.Fatalf("a peer not paired yet: %+v %+v", got["movie/tmdb/1"], got["series/tmdb/2"])
	}
	s.SetPeerState(ctx, p.ID, PeerTheirs, PeerPaired)
	got := read()
	if f := got["movie/tmdb/1"]; len(f.Peers) != 1 || f.Peers[0] != p.ID || len(f.Items) != 0 {
		t.Fatalf("film: %+v", f)
	}
	// The series: e1 (both), e2, and the one by its ID; not the special.
	if se := got["series/tmdb/2"]; se.Have != 3 || len(se.Peers) != 1 {
		t.Fatalf("series: have %d, peers %v", se.Have, se.Peers)
	}
	if got["series/tmdb/2/s1"].Have != 2 || got["series/tmdb/2/s0"].Have != 1 {
		t.Fatalf("seasons: %d, specials %d", got["series/tmdb/2/s1"].Have, got["series/tmdb/2/s0"].Have)
	}
	s1, _ := ParseTitleKey("series/tmdb/2/s1")
	if eps, err := s.SeasonEpisodes(ctx, s1, false); err != nil || !slices.Equal(eps, []int{1, 2}) {
		t.Fatalf("season 1's episodes: %v %v", eps, err)
	}
	if seasons, err := s.SeriesSeasons(ctx, s1.Series(), nil, false); err != nil || !slices.Equal(seasons, []int{0, 1}) {
		t.Fatalf("seasons: %v %v", seasons, err)
	}
	if m, _ := s.TitlePeers(ctx, keys); len(m["movie/tmdb/1"]) != 1 || len(m["series/tmdb/2/s0"]) != 0 {
		t.Fatalf("TitlePeers: %v", m)
	}

	// For a profile with an age limit, a server not trusted (as at first)
	// holds nothing: our own episode alone, no season of its own.
	if u, _ := s.UntrustedPeers(ctx); !u[p.ID] {
		t.Fatalf("untrusted: %v", u)
	}
	series, season := s1.Series(), s1
	if n, err := s.TrustedEpisodes(ctx, []TitleRef{series, season}); err != nil || n[series.Key()] != 1 || n[season.Key()] != 1 {
		t.Fatalf("trusted episodes, none trusted: %v %v", n, err)
	}
	if eps, _ := s.SeasonEpisodes(ctx, s1, true); !slices.Equal(eps, []int{1}) {
		t.Fatalf("season 1's episodes, none trusted: %v", eps)
	}
	if seasons, _ := s.SeriesSeasons(ctx, s1.Series(), nil, true); !slices.Equal(seasons, []int{1}) {
		t.Fatalf("seasons, none trusted: %v", seasons)
	}
	if src, _ := s.PeerSources(ctx, "movie/tmdb/1", true); len(src) != 0 {
		t.Fatalf("sources, none trusted: %v", src)
	}
	if err := s.SetPeerTrusted(ctx, p.ID, true); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.TrustedEpisodes(ctx, []TitleRef{series, season}); n[series.Key()] != 3 || n[season.Key()] != 2 {
		t.Fatalf("trusted episodes: %v", n)
	}
	if src, _ := s.PeerSources(ctx, "movie/tmdb/1", true); len(src) != 1 {
		t.Fatalf("sources, trusted: %v", src)
	}
	if trusted, _ := s.PeerTrusted(ctx, p.ID); !trusted {
		t.Fatal("not trusted")
	}
}

// Listings read paired servers' films and series too: not for a profile
// limited to some libraries, nor one a tag of theirs is hidden from; an
// entry keeps its ID while wanted, and a title its arrival while held
// (the first reading's, old).
func TestPeerListing(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	now := time.Unix(1_000_000, 0)
	s.now = func() time.Time { return now }
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{3}, 32), "https://a.example.org", "A", nil)
	s.SetPeerState(ctx, p.ID, PeerTheirs, PeerPaired)
	s.SetPeerWants(ctx, p.ID, []PeerLibrary{{ID: "x", Name: "Films", Kind: "movies"}})
	menu, _ := s.MenuLibraries(ctx, false)
	if len(menu) != 0 {
		t.Fatalf("an entry holding nothing: %+v", menu)
	}
	s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "movie/tmdb/1", Kind: "movie", Library: "x"}, {Key: "movie/tmdb/2", Kind: "movie", Library: "x"},
		{Key: "movie/tmdb/3", Kind: "movie", Library: "x"}})
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "1", Name: "One"}, []byte(`{}`), now)
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "2", Name: "Two", Keywords: []string{"Horror"}}, []byte(`{}`), now)
	// 3: TMDB's page of it isn't kept, so it isn't listed.
	menu, _ = s.MenuLibraries(ctx, false)
	if len(menu) != 1 || menu[0].Name != "Films (A)" || len(menu[0].ID) != 32 {
		t.Fatalf("menu: %+v", menu)
	}
	list := func(q ListQuery) []string {
		t.Helper()
		q.Sort, q.Limit = "name", 10
		ids, err := s.ListCatalog(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		keys, _ := s.TitleKeys(ctx, ids)
		var out []string
		for _, id := range ids {
			out = append(out, keys[id])
		}
		if n, _ := s.CountCatalog(ctx, q); n != len(out) {
			t.Fatalf("count %d for %v", n, out)
		}
		return out
	}
	if got := list(ListQuery{LibraryID: menu[0].ID}); len(got) != 2 || got[0] != "movie/tmdb/1" {
		t.Fatalf("the entry: %v", got)
	}
	if got := list(ListQuery{Access: &Access{BlockedTags: []string{"horror"}}}); len(got) != 1 || got[0] != "movie/tmdb/1" {
		t.Fatalf("horror hidden: %v", got)
	}
	if got := list(ListQuery{Access: &Access{Libraries: []string{menu[0].ID}}}); len(got) != 0 {
		t.Fatalf("limited to some libraries: %v", got)
	}
	if got := list(ListQuery{Kinds: []string{"episode"}}); len(got) != 0 {
		t.Fatalf("episodes: %v", got)
	}
	// In a genre the server leaves out: neither listed nor counted, nor
	// in the genres' counts (rule 43).
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "2", Name: "Two", Keywords: []string{"Horror"},
		Genres: []TitleGenre{{ID: 27, Name: "Horreur"}}}, []byte(`{"genres":["Horreur"]}`), now)
	s.SetGenresLeftOut(ctx, GenresLeftOut{Movie: []int{27}})
	if got := list(ListQuery{LibraryID: menu[0].ID}); len(got) != 1 || got[0] != "movie/tmdb/1" {
		t.Fatalf("a genre left out: %v", got)
	}
	if genres, err := s.CatalogGenres(ctx, "", nil, nil); err != nil || len(genres) != 0 {
		t.Fatalf("genres with a left-out one: %+v %v", genres, err)
	}
	s.SetGenresLeftOut(ctx, GenresLeftOut{})
	if got, err := s.SearchLibrary(ctx, "one", 10, false); err != nil || len(got) != 1 || got[0] != "movie/tmdb/1" {
		t.Fatalf("search: %v %v", got, err)
	}
	// Read again later: the entry and the arrival are kept.
	now = now.Add(time.Hour)
	s.SetPeerWants(ctx, p.ID, []PeerLibrary{{ID: "x", Name: "Movies", Kind: "films"}, {ID: "y", Name: "Series", Kind: "series"}})
	s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "movie/tmdb/1", Kind: "movie", Library: "x"}, {Key: "movie/tmdb/2", Kind: "movie", Library: "x"},
		{Key: "movie/tmdb/4", Kind: "movie", Library: "x"}})
	again, _ := s.MenuLibraries(ctx, false)
	if len(again) != 1 || again[0].ID != menu[0].ID || again[0].Name != "Movies (A)" {
		t.Fatalf("menu again: %+v (was %+v)", again, menu)
	}
	// "Recently added" from first sight: the first reading's titles count
	// as old (the paired server held them already); one first seen in a
	// later reading arrived then.
	var added, later int64
	s.read.QueryRow(`SELECT added_at FROM peer_titles WHERE title_key = 'movie/tmdb/1'`).Scan(&added)
	s.read.QueryRow(`SELECT added_at FROM peer_titles WHERE title_key = 'movie/tmdb/4'`).Scan(&later)
	if added != 0 || later != 1_003_600 {
		t.Fatalf("arrivals: %d %d", added, later)
	}
	if got := list(ListQuery{Sort: "latest"}); len(got) != 2 {
		t.Fatalf("latest: %v", got)
	}
	s.LabelPeerWant(ctx, p.ID, "x", "Theirs")
	if again, _ := s.MenuLibraries(ctx, false); again[0].Name != "Theirs" {
		t.Fatalf("labelled: %+v", again)
	}
	if err := s.LabelPeerWant(ctx, p.ID, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("labelling what isn't wanted: %v", err)
	}
	// A library no longer wanted: gone from the menu and the listings, its
	// titles with it at once.
	s.SetPeerWants(ctx, p.ID, nil)
	if got := list(ListQuery{}); len(got) != 0 {
		t.Fatalf("after: %v", got)
	}
	var left int
	s.read.QueryRow(`SELECT count(*) FROM peer_titles WHERE peer_id = ?`, p.ID).Scan(&left)
	if left != 0 {
		t.Fatalf("%d titles left of a library no longer wanted", left)
	}
}

// What a paired server is told of each title (MSFP video, sections 3 and
// 4): TMDB's keys only, never a title known by IMDb's or TheTVDB's ID; an
// episode of a file holding several, the others it holds (with); films,
// episodes, their other IDs as TMDB gives them (films and series keyed by
// TMDB none: proposal 17); films and episodes, their copies, and the copy
// of an episode a file holds after its first is that file's.
func TestPeerTitlesVideoMembers(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	n := func(i int) *int { return &i }
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(1), Kind: "movie", Name: "The Matrix", SortName: "matrix", TMDB: "603", LibraryID: "lib"},
		{ID: id(2), Kind: "movie", Name: "Known by IMDb", SortName: "k", IMDb: "tt0133093", LibraryID: "lib"},
		{ID: id(3), Kind: "series", Name: "By TVDB", SortName: "b", TVDB: "81189", LibraryID: "lib"},
		{ID: id(4), Kind: "season", Name: "S1", SortName: "s1", SeriesID: id(3), SeasonNumber: n(1), LibraryID: "lib"},
		{ID: id(10), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399", LibraryID: "lib"},
		{ID: id(11), Kind: "season", Name: "S1", SortName: "s1", SeriesID: id(10), SeasonNumber: n(1), LibraryID: "lib"},
		{ID: id(12), Kind: "episode", Name: "E1-E2", SortName: "e1", SeriesID: id(10), SeasonID: id(11), SeasonNumber: n(1),
			EpisodeNumber: n(1), EpisodeNumberEnd: n(2), LibraryID: "lib", AudioTags: []string{"en"}},
		{ID: id(13), Kind: "episode", Name: "E3", SortName: "e3", SeriesID: id(10), SeasonID: id(11), SeasonNumber: n(1),
			EpisodeNumber: n(3), LibraryID: "lib"},
	}, 1)
	s.db.ExecContext(ctx, `INSERT INTO own_episodes (series, season, episode, tmdb_id) VALUES ('1399', 1, 1, 63056), ('1399', 1, 2, 63057)`)
	s.db.ExecContext(ctx, `INSERT INTO catalog_titles (kind, tmdb, name, overview, seen_at, imdb, tvdb)
		VALUES ('movie', '603', 'The Matrix', '', 0, 'tt0133093', NULL), ('series', '1399', 'GoT', '', 0, 'tt0944947', '121361')`)
	s.db.ExecContext(ctx, `INSERT INTO episode_imdb (series, tmdb_id, imdb, checked_at) VALUES ('1399', 63056, 'tt1480055', 0), ('1399', 63057, 'bad', 0)`)
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	// Copies: the film's and the file of two episodes', read; the third
	// episode's, a stacked film's two files (never offered).
	for i, item := range []string{id(1), id(12), id(13)} {
		parts := 1
		if i == 2 {
			parts = 2
		}
		c := IndexedCopy{CopyID: "v" + item[6:], ItemID: item, SourceID: item, Fingerprint: "x1-" + item, ETag: "etag" + item[14:],
			Size: 1000, Parts: parts, Streams: map[string]int{"a1": 1},
			Facts: wire.Copy{DurationMs: 60_000, MediaType: "video/matroska", Size: 1000, AudioTracks: []wire.CopyAudio{{ID: "a1", Codec: "aac", Channels: 2, Language: "en"}}}}
		if err := s.PutCopy(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	cat := MSFPCatalog{S: s}
	page, err := cat.Titles(ctx, []string{"lib"}, "", 100)
	if err != nil || page.More {
		t.Fatal(err, page.More)
	}
	byKey := map[string]*msfp.VideoTitle{}
	var keys []string
	for _, pt := range page.Titles {
		v := pt.(*msfp.VideoTitle)
		byKey[v.Key] = v
		keys = append(keys, v.Key)
	}
	want := []string{"movie/tmdb/603", "series/tmdb/1399", "series/tmdb/1399/e63056", "series/tmdb/1399/e63057",
		"series/tmdb/1399/s1", "series/tmdb/1399/s1/e3"}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys %v, want %v", keys, want)
	}
	if w := byKey["series/tmdb/1399/e63056"].With; !slices.Equal(w, []string{"series/tmdb/1399/e63057"}) {
		t.Errorf("the file's first episode: with %v", w)
	}
	if w := byKey["series/tmdb/1399/e63057"].With; !slices.Equal(w, []string{"series/tmdb/1399/e63056"}) {
		t.Errorf("the file's second episode: with %v", w)
	}
	if w := byKey["series/tmdb/1399/s1/e3"].With; w != nil {
		t.Errorf("an episode alone in its file: with %v", w)
	}
	// Proposal 17: films and series keyed by TMDB carry no other IDs.
	if ids := byKey["movie/tmdb/603"].IDs; ids != nil {
		t.Errorf("film ids %v", ids)
	}
	if ids := byKey["series/tmdb/1399"].IDs; ids != nil {
		t.Errorf("series ids %v", ids)
	}
	if ids := byKey["series/tmdb/1399/e63056"].IDs; len(ids) != 1 || ids["imdb"] != "tt1480055" {
		t.Errorf("episode ids %v", ids)
	}
	// Each episode keyed by its TMDB ID has its place in TMDB's order
	// (MSFP video section 4.1); nothing else has one.
	for key, want := range map[string]msfp.Place{"series/tmdb/1399/e63056": {Season: 1, Episode: 1}, "series/tmdb/1399/e63057": {Season: 1, Episode: 2}} {
		if p := byKey[key].Place; p == nil || *p != want {
			t.Errorf("%s place %v, want %v", key, p, want)
		}
	}
	if p := byKey["movie/tmdb/603"].Place; p != nil {
		t.Errorf("a film has a place: %v", p)
	}
	if ids := byKey["series/tmdb/1399/e63057"].IDs; ids != nil {
		t.Errorf("an IMDb ID not in its form sent: %v", ids)
	}
	// Each film and episode carries its copies from the copy index, their
	// ID the engine's handle (the copy's ID, wherever its file is): the
	// second episode, the file's; a stacked film's, none. Series and
	// seasons, none.
	for key, want := range map[string]string{"movie/tmdb/603": "v" + id(1)[6:], "series/tmdb/1399/e63056": "v" + id(12)[6:],
		"series/tmdb/1399/e63057": "v" + id(12)[6:]} {
		if c := byKey[key].Copies; len(c) != 1 || c[0].ID != want || c[0].ETag != "etag"+want[9:] || len(c[0].AudioTracks) != 1 {
			t.Errorf("%s copies %+v", key, c)
		}
	}
	for _, key := range []string{"series/tmdb/1399/s1/e3", "series/tmdb/1399", "series/tmdb/1399/s1"} {
		if c := byKey[key].Copies; len(c) != 0 {
			t.Errorf("%s copies %+v", key, c)
		}
	}
	// A handle is found through a library offered, never another.
	handle := "v" + id(12)[6:]
	if c, ok, err := s.CopyByHandle(ctx, handle, []string{"other", "lib"}); err != nil || !ok || c.ItemID != id(12) {
		t.Errorf("by its handle: %+v %v %v", c, ok, err)
	}
	for _, libs := range [][]string{{"other"}, nil} {
		if _, ok, err := s.CopyByHandle(ctx, handle, libs); err != nil || ok {
			t.Errorf("found with libraries %v, which don't hold it", libs)
		}
	}
	if _, ok, _ := s.CopyByHandle(ctx, handle+"-lib", []string{"lib"}); ok {
		t.Error("a handle with a library found")
	}
	if other, _ := cat.Titles(ctx, []string{"other"}, "", 100); len(other.Titles) != 0 {
		t.Errorf("titles in a library not asked for: %+v", other.Titles)
	}
	// A page looked at whole is full, whatever was left out of it.
	if page, _ := cat.Titles(ctx, []string{"lib"}, "", len(want)); !page.More {
		t.Error("a full page not said so")
	}
}

// A paired server's with is kept with its episode, for watching them all.
func TestPeerWith(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	key, _ := hex.DecodeString(strings.Repeat("cd", 32))
	p, err := s.AddPeer(ctx, key, "https://b.example.org", "B", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "series/tmdb/1/e1", Kind: "episode", Library: "L",
		With: []string{"series/tmdb/1/e2"}}, {Key: "series/tmdb/1/e3", Kind: "episode", Library: "L"}}); err != nil {
		t.Fatal(err)
	}
	if w, err := s.PeerWith(ctx, p.ID, "series/tmdb/1/e1"); err != nil || !slices.Equal(w, []string{"series/tmdb/1/e2"}) {
		t.Errorf("%v %v", w, err)
	}
	for _, k := range []string{"series/tmdb/1/e3", "series/tmdb/1/e9"} {
		if w, err := s.PeerWith(ctx, p.ID, k); err != nil || w != nil {
			t.Errorf("%s: %v %v", k, w, err)
		}
	}
	var got []msfp.Title
	s.MSFP().Read(ctx, func(tx msfp.Tx) error {
		var err error
		got, err = tx.PeerTitles(p.ID, "", 10)
		return err
	})
	if len(got) != 2 || !slices.Equal(got[0].(*msfp.VideoTitle).With, []string{"series/tmdb/1/e2"}) {
		t.Errorf("%+v", got)
	}
}

// A change number with no title changed: above every one before, and
// never listed.
func TestCatalogBumpSeq(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	cat := MSFPCatalog{S: s}
	before, _ := cat.Seq(ctx)
	seq, err := cat.BumpSeq(ctx)
	if err != nil || seq != before+1 {
		t.Fatalf("bumped to %d from %d: %v", seq, before, err)
	}
	if now, _ := cat.Seq(ctx); now != seq {
		t.Fatalf("seq %d after a bump to %d", now, seq)
	}
	page, err := cat.Changes(ctx, []string{"lib"}, before, "", 10)
	if err != nil || len(page.Present)+len(page.Gone) != 0 {
		t.Fatalf("a bump listed: %+v %v", page, err)
	}
}

// Pictures: each item's, from its copy read from its file, kept stepped
// (the title pages' summary); none from the index. A new picture is a
// change of the title.
func TestPictures(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	s.PutCatalog(ctx, []CatalogItem{
		{ID: id(1), Kind: "movie", Name: "Heat", SortName: "heat", TMDB: "949", LibraryID: "lib"},
		{ID: id(2), Kind: "movie", Name: "Heat", SortName: "heat", TMDB: "949", LibraryID: "lib"},
	}, 1)
	if err := s.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	var kept string
	s.db.QueryRowContext(ctx, `SELECT coalesce(picture, '') FROM catalog_items WHERE id = ?`, id(1)).Scan(&kept)
	if kept != "" {
		t.Errorf("a picture before any copy was read: %s", kept)
	}
	if err := s.PutCopy(ctx, probedCopy(id(1), id(1), "vone", 1080)); err != nil {
		t.Fatal(err)
	}
	s.db.QueryRowContext(ctx, `SELECT picture FROM catalog_items WHERE id = ?`, id(1)).Scan(&kept)
	if kept != `{"height":1080}` {
		t.Errorf("kept: %s", kept)
	}
	// Indexed again: the copy's picture stays.
	s.PutCatalog(ctx, []CatalogItem{{ID: id(1), Kind: "movie", Name: "Heat", SortName: "heat", TMDB: "949", LibraryID: "lib"}}, 1)
	s.db.QueryRowContext(ctx, `SELECT coalesce(picture, '') FROM catalog_items WHERE id = ?`, id(1)).Scan(&kept)
	if kept != `{"height":1080}` {
		t.Errorf("after a catalog read: %s", kept)
	}
	cat := MSFPCatalog{S: s}
	head, _, _ := s.TitleChanges(ctx)
	if err := s.PutCopy(ctx, probedCopy(id(1), id(1), "vone", 720)); err != nil {
		t.Fatal(err)
	}
	changes, err := cat.Changes(ctx, []string{"lib"}, head, "", 10)
	if err != nil || len(changes.Present) != 1 {
		t.Errorf("a new picture: %+v %v", changes, err)
	}
}

// A forgotten key comes back as it was kept: revoked and blocked too. A
// block (MSFP core section 7.4) keeps the server out of every group; one
// lost here let a blocked server pair again through a group.
func TestForgottenKeyRoundTrip(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	at := time.Unix(1800000000, 0)
	keys := []msfp.ForgottenKey{
		{KeyHash: bytes.Repeat([]byte{1}, 32), At: at},
		{KeyHash: bytes.Repeat([]byte{2}, 32), At: at, Revoked: true},
		{KeyHash: bytes.Repeat([]byte{3}, 32), At: at, Blocked: true},
	}
	if err := s.MSFP().Update(ctx, func(tx msfp.Tx) error {
		for _, k := range keys {
			if err := tx.Forget(k); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range keys {
		var got *msfp.ForgottenKey
		if err := s.MSFP().Read(ctx, func(tx msfp.Tx) error {
			var err error
			got, err = tx.Forgotten(want.KeyHash)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if got == nil || got.Revoked != want.Revoked || got.Blocked != want.Blocked || !got.At.Equal(want.At) {
			t.Errorf("kept %+v, read back %+v", want, got)
		}
	}
	// Blocked again later, or unblocked: the latest write holds.
	k := keys[2]
	k.Blocked = false
	if err := s.MSFP().Update(ctx, func(tx msfp.Tx) error { return tx.Forget(k) }); err != nil {
		t.Fatal(err)
	}
	s.MSFP().Read(ctx, func(tx msfp.Tx) error {
		if got, _ := tx.Forgotten(k.KeyHash); got == nil || got.Blocked {
			t.Errorf("after unblocking: %+v", got)
		}
		return nil
	})
}

// A series a paired server keyed by TheTVDB, then by TMDB, is still held
// after the reading that sends the new key.
func TestPeerTitleRekeyed(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{4}, 32), "https://a.example.org", "A", nil)
	if err := s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "series/tvdb/81189", Kind: "series", Library: "x", IDs: map[string]string{"tmdb": "1396"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "series/tmdb/1396", Kind: "series", Library: "x"}}); err != nil {
		t.Fatal(err)
	}
	var n int
	var peerKey *string
	s.db.QueryRowContext(ctx, `SELECT count(*), max(peer_key) FROM peer_titles WHERE peer_id = ? AND title_key = 'series/tmdb/1396'`, p.ID).Scan(&n, &peerKey)
	if n != 1 || peerKey != nil {
		t.Fatalf("re-keyed series: %d rows, their key %v", n, peerKey)
	}
}
