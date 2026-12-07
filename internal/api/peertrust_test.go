package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/store"
)

// A profile with an age limit gets a paired server's titles only once the
// operator trusts it (decided 2026-11-29): until then nothing of it shows
// (listings, the menu, search, title pages, where Play plays from); then
// its titles do, within the age, and this server's own copies always come
// first. Other profiles see a paired server's titles either way.
func TestPeerTitlesForKidsOnlyWhenTrusted(t *testing.T) {
	ctx := context.Background()
	var stB, stA *store.Store
	var b, a *msfp.Engine
	newServerWith(t, options{store: &stB, federation: &b, fedName: "Bee"})
	stB.PutCatalog(ctx, []store.CatalogItem{{ID: fmt.Sprintf("%032x", 1), Kind: "movie", Name: "Heat", SortName: "heat",
		TMDB: "949", LibraryID: "films"}, {ID: fmt.Sprintf("%032x", 2), Kind: "movie", Name: "Up", SortName: "up",
		TMDB: "14160", LibraryID: "films"}}, 1)
	stB.RefreshTitleKeys(ctx)
	// B's copies: Up in English and German.
	bCopy := func(n int, audio ...string) {
		t.Helper()
		item := fmt.Sprintf("%032x", n)
		c := wire.Copy{DurationMs: 60_000, MediaType: "video/matroska", Size: 1000,
			Video: &wire.VideoStream{Codec: "h264", Codecs: "avc1.640028", Width: 1920, Height: 1080, BitDepth: 8}}
		streams := map[string]int{"v": 0}
		for i, l := range audio {
			id := fmt.Sprintf("a%d", i+1)
			c.AudioTracks = append(c.AudioTracks, wire.CopyAudio{ID: id, Codec: "aac", Codecs: "mp4a.40.2", Channels: 2, Language: l})
			streams[id] = i + 1
		}
		if err := stB.PutCopy(ctx, store.IndexedCopy{CopyID: fmt.Sprintf("v%026d", n), ItemID: item, SourceID: item,
			Fingerprint: fmt.Sprintf("x1-%d", n), ETag: fmt.Sprintf("etag%018d", n), Size: 1000, Parts: 1, Facts: c,
			Streams: streams}); err != nil {
			t.Fatal(err)
		}
	}
	bCopy(1, "en")
	bCopy(2, "en", "de")
	stB.SetMediaLibraries(ctx, []store.MediaLibrary{{ID: "films", Name: "Films", Kind: "films"}})

	// A has Up itself, in English only; both films are for all ages.
	srvA, _ := newServerWith(t, options{store: &stA, federation: &a, fedName: "A"})
	stA.PutCatalog(ctx, []store.CatalogItem{{ID: fmt.Sprintf("%032x", 9), Kind: "movie", Name: "Up", SortName: "up",
		TMDB: "14160", LibraryID: "mine", AudioTags: []string{"en"}}}, 1)
	stA.RefreshTitleKeys(ctx)
	if err := stA.PutCopy(ctx, store.IndexedCopy{CopyID: fmt.Sprintf("v%026d", 9), ItemID: fmt.Sprintf("%032x", 9),
		SourceID: fmt.Sprintf("%032x", 9), Fingerprint: "x1-9", ETag: fmt.Sprintf("etag%018d", 9), Size: 1000, Parts: 1,
		Streams: map[string]int{"v": 0, "a1": 1}, Languages: &store.CopyLanguages{AudioLanguages: []string{"en"}, Audio: []string{"en"}},
		Facts: wire.Copy{DurationMs: 60_000, MediaType: "video/matroska", Size: 1000,
			Video:       &wire.VideoStream{Codec: "h264", Codecs: "avc1.640028", Width: 1280, Height: 720, BitDepth: 8},
			AudioTracks: []wire.CopyAudio{{ID: "a1", Codec: "aac", Codecs: "mp4a.40.2", Channels: 2, Language: "en"}}}}); err != nil {
		t.Fatal(err)
	}
	stA.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	if err := stA.SetBranding(ctx, true, "Zed"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, f := range []struct{ tmdb, name string }{{"949", "Heat"}, {"14160", "Up"}} {
		stA.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: f.tmdb, Name: f.name, Year: 2000}, []byte(`{}`), now)
		stA.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: f.tmdb}, map[string][]string{"US": {"G"}}, "2000-01-01", "2000-01-01", now)
	}
	aOnB, bOnA := pairEngines(t, b, a)
	if err := b.SetOffers(ctx, aOnB.ID, []string{"films"}); err != nil {
		t.Fatal(err)
	}
	wantAll(t, a, bOnA.ID)

	titles := func() []string {
		t.Helper()
		var p page
		if status := get(t, srvA, "/api/v1/titles?kind=movie&kind=series&sort=name", &p); status != 200 {
			t.Fatalf("titles: %d", status)
		}
		var out []string
		for _, it := range p.Items {
			out = append(out, it.Name)
		}
		if p.TotalCount != len(out) {
			t.Fatalf("titles: total %d for %v", p.TotalCount, out)
		}
		return out
	}
	menu := func() bool {
		t.Helper()
		var p page
		get(t, srvA, "/api/v1/libraries", &p)
		return slices.ContainsFunc(p.Items, func(l struct{ ID, Kind, Name string }) bool { return l.Name == "Films (Bee)" })
	}
	searched := func(q string) []string {
		t.Helper()
		_, body := post(t, srvA, "/api/v1/search", `{"query":"`+q+`"}`)
		var out struct{ Titles []struct{ Name string } }
		json.Unmarshal([]byte(body), &out)
		var names []string
		for _, ti := range out.Titles {
			names = append(names, ti.Name)
		}
		return names
	}
	type titlePage struct {
		Playable bool
		Sources  []struct {
			Name  string
			Local bool
		}
		Copies []struct{ ID string }
	}
	sources := func(id string) (titlePage, string) {
		t.Helper()
		var p titlePage
		get(t, srvA, "/api/v1/titles/"+id, &p)
		var out []string
		for _, s := range p.Sources {
			out = append(out, fmt.Sprintf("%s/%v", s.Name, s.Local))
		}
		return p, strings.Join(out, " ")
	}

	// The owner, in German: Bee's titles, and Bee's Up first (only it has
	// German).
	var me struct {
		AccountID     string
		ActiveProfile struct{ ID string }
	}
	get(t, srvA, "/api/v1/me", &me)
	owner := me.ActiveProfile.ID
	if err := stA.SetAudioLanguage(ctx, me.AccountID, owner, "de"); err != nil {
		t.Fatal(err)
	}
	if got := titles(); !slices.Equal(got, []string{"Heat", "Up"}) || !menu() {
		t.Fatalf("owner, Bee not trusted: %v, menu %v", got, menu())
	}
	if _, got := sources("title_movie_tmdb_14160"); got != "Bee/false Zed/true" {
		t.Errorf("owner, Up in German: %s", got)
	}

	// A kids profile of 6, in German: nothing of Bee's while it isn't
	// trusted (off by default).
	code, body := post(t, srvA, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":6}`)
	if code != 201 {
		t.Fatalf("kids profile: %d %s", code, body)
	}
	var kid struct{ ID string }
	json.Unmarshal([]byte(body), &kid)
	if err := stA.SetAudioLanguage(ctx, me.AccountID, kid.ID, "de"); err != nil {
		t.Fatal(err)
	}
	// The owner's PIN, asked too when coming back to it from the kid.
	if code, body := put(t, srvA, "PUT", "/api/v1/profiles/"+owner+"/pin", `{"pin":"1234"}`); code != 204 {
		t.Fatalf("owner's PIN: %d %s", code, body)
	}
	post(t, srvA, "/api/v1/profiles/"+kid.ID+"/activate", `{}`)
	if got := titles(); !slices.Equal(got, []string{"Up"}) {
		t.Errorf("kid, Bee not trusted: %v", got)
	}
	if menu() {
		t.Error("kid, Bee not trusted: Bee's library in the menu")
	}
	if got := searched("heat"); len(got) != 0 {
		t.Errorf("kid, Bee not trusted, searching Heat: %v", got)
	}
	if p, got := sources("title_movie_tmdb_949"); got != "" || p.Playable || len(p.Copies) != 0 {
		t.Errorf("kid, Bee not trusted, Heat: %s %+v", got, p)
	}
	if p, got := sources("title_movie_tmdb_14160"); got != "Zed/true" || len(p.Copies) != 1 {
		t.Errorf("kid, Bee not trusted, Up: %s %+v", got, p)
	}

	// Trusted: Bee's titles too, but Up from this server first, though
	// only Bee's has German.
	if err := stA.SetPeerTrusted(ctx, bOnA.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := titles(); !slices.Equal(got, []string{"Heat", "Up"}) || !menu() {
		t.Errorf("kid, Bee trusted: %v, menu %v", got, menu())
	}
	if got := searched("heat"); !slices.Equal(got, []string{"Heat"}) {
		t.Errorf("kid, Bee trusted, searching Heat: %v", got)
	}
	if p, got := sources("title_movie_tmdb_949"); got != "Bee/false" || !p.Playable {
		t.Errorf("kid, Bee trusted, Heat: %s %+v", got, p)
	}
	if _, got := sources("title_movie_tmdb_14160"); got != "Zed/true Bee/false" {
		t.Errorf("kid, Bee trusted, Up in German: %s", got)
	}

	// The owner, again: as before.
	loggedInAgain(t, stA, subject, time.Now())
	post(t, srvA, "/api/v1/profiles/"+owner+"/activate", `{"pin":"1234"}`)
	if _, got := sources("title_movie_tmdb_14160"); got != "Bee/false Zed/true" {
		t.Errorf("owner, Bee trusted, Up in German: %s", got)
	}

	// The panel showing the library's titles only: a paired server's count
	// as the library's (decided 2026-12-07), a film nobody has doesn't.
	stA.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "100", Name: "Nowhere", Year: 2000}, []byte(`{}`), now)
	stA.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: "100"}, nil, "2000-01-01", "2000-01-01", now)
	if code := get(t, srvA, "/api/v1/titles/title_movie_tmdb_100", nil); code != 200 {
		t.Fatalf("owner, a film nobody has, before: %d", code)
	}
	stA.SetTitlesShown(ctx, "library")
	if got := titles(); !slices.Equal(got, []string{"Heat", "Up"}) || !menu() {
		t.Errorf("the library's only: %v, menu %v", got, menu())
	}
	if got := searched("heat"); !slices.Equal(got, []string{"Heat"}) {
		t.Errorf("the library's only, searching Heat: %v", got)
	}
	if p, got := sources("title_movie_tmdb_949"); got != "Bee/false" || !p.Playable {
		t.Errorf("the library's only, Heat: %s %+v", got, p)
	}
	if code := get(t, srvA, "/api/v1/titles/title_movie_tmdb_100", nil); code != 404 {
		t.Errorf("the library's only, a film nobody has: %d", code)
	}
}
