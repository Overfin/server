package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/ratings"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// fakeTMDB answers discovery as TMDB would: two films trending (949, in
// the library; 100, missing, with an unsafe poster) and a series, two
// films upcoming, and their certifications.
type fakeTMDB struct{}

func discoveredFilm(id int, poster string) tmdb.Title {
	t, _ := tmdb.MakeTitle(id, "movie", fmt.Sprintf("Film %d <i>!</i>", id), "1995-12-15", "A film.", poster, "")
	return t
}

func (fakeTMDB) Discover(_ context.Context, list, kind string, page int) (*tmdb.Page, error) {
	out := &tmdb.Page{Page: page, TotalPages: 1}
	switch {
	case list == "upcoming" && kind == "movie":
		out.Titles = []tmdb.Title{discoveredFilm(777, "/poster777abcdef.jpg"), discoveredFilm(778, "/poster778abcdef.jpg")}
	case list == "trending" && kind == "movie":
		out.Titles = []tmdb.Title{discoveredFilm(949, "/poster949abcdef.jpg"), discoveredFilm(100, "../../etc/passwd")}
	case list == "trending" && kind == "series":
		series, _ := tmdb.MakeTitle(1399, "series", "A series", "", "", "", "")
		out.Titles = []tmdb.Title{series}
	}
	return out, nil
}

func (fakeTMDB) Certifications(_ context.Context, kind string) (map[string][]tmdb.Certification, error) {
	if kind == "series" {
		return tmdb.MakeScales(map[string][]tmdb.Scale{"US": {{Certification: "TV-Y", Order: 1}}}), nil
	}
	return tmdb.MakeScales(map[string][]tmdb.Scale{"US": {{Certification: "G", Meaning: "All ages", Order: 1}, {Certification: "PG", Order: 2}},
		"bad": {{Certification: "X", Order: 1}}}), nil
}

func (fakeTMDB) Release(_ context.Context, kind string, id int) (*tmdb.Release, error) {
	switch {
	case kind == "movie" && (id == 949 || id == 555):
		return &tmdb.Release{Ratings: tmdb.Ratings{"US": {"G"}}, Released: "1995-12-15", AtHome: "1996-06-01"}, nil
	case kind == "movie" && id == 100:
		return &tmdb.Release{Ratings: tmdb.Ratings{"US": {"PG"}}}, nil
	}
	return nil, tmdb.ErrNotFound
}

func TestDiscover(t *testing.T) {
	var st *store.Store
	s := fakeTMDB{}
	srv, fake := newServerWith(t, options{discovery: true, store: &st})
	fake.partnerSeesAll = true // the kids profile below
	// The library has film 949: item 3 (which the fake Jellyfin serves).
	if err := st.PutCatalog(context.Background(), []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 3), Kind: "movie", Name: "Heat", SortName: "Heat", TMDB: "949"},
	}, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(context.Background())
	st.SetCatalogState(context.Background(), store.CatalogState{Pass: 1})
	st.SetTitlesShown(context.Background(), "all") // whether titles are out is another test's
	// The lists, read in the background as Overfin does.
	lists := catalog.NewLists(func() tmdb.Source { return s }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 1)
	if err := lists.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	type title struct {
		ID, Kind, Name, Availability string
		Images                       *struct{ Primary *struct{ URL string } }
	}
	var out struct {
		Items      []title
		NextCursor string
	}
	if code := get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie&availability=all", &out); code != 200 {
		t.Fatalf("discover: %d", code)
	}
	if len(out.Items) != 2 || out.NextCursor != "" {
		t.Fatalf("items: %+v", out)
	}
	have, missing := out.Items[0], out.Items[1]
	if have.ID != "title_movie_tmdb_949" || have.Availability != "available" || have.Kind != "movie" || strings.Contains(have.Name, "<") {
		t.Errorf("in the library: %+v", have)
	}
	if missing.ID != "title_movie_tmdb_100" || missing.Availability != "missing" || missing.Images != nil {
		t.Errorf("missing (and its unsafe poster dropped): %+v", missing)
	}

	// Filters; without one, Discovery's: only what isn't available yet.
	for avail, want := range map[string]string{"library": "title_movie_tmdb_949", "missing": "title_movie_tmdb_100", "": "title_movie_tmdb_100"} {
		out.Items = nil
		get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie&availability="+avail, &out)
		if len(out.Items) != 1 || out.Items[0].ID != want {
			t.Errorf("%s: %+v", avail, out.Items)
		}
	}
	// A genre left out hides the title no library has, not the other.
	ctx := context.Background()
	for _, id := range []string{"949", "100"} {
		if err := st.PutTitles(ctx, []store.Title{{Kind: "movie", TMDB: id, Name: "Film " + id, ListGenres: []int{80, 18}}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	st.SetGenresLeftOut(ctx, store.GenresLeftOut{Series: []int{80}}) // a series genre: films stay
	out.Items = nil
	get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie&availability=all", &out)
	if len(out.Items) != 2 {
		t.Errorf("a series genre left out: %+v", out.Items)
	}
	st.SetGenresLeftOut(ctx, store.GenresLeftOut{Movie: []int{80}})
	out.Items = nil
	get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie&availability=all", &out)
	if len(out.Items) != 1 || out.Items[0].ID != "title_movie_tmdb_949" {
		t.Errorf("crime left out: %+v", out.Items)
	}
	st.SetGenresLeftOut(ctx, store.GenresLeftOut{})

	for _, bad := range []string{"list=nope&mediaKind=movie", "list=trending&mediaKind=book",
		"list=trending&mediaKind=movie&availability=x", "list=trending&mediaKind=movie&extra=1"} {
		if code := get(t, srv, "/api/v1/discover?"+bad, nil); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}

	// An image ID with a path TMDB never gave is refused before TMDB is
	// asked for anything.
	if code := get(t, srv, "/api/v1/images/tmdbart_poster_inventedpath1_jpg", nil); code != 404 {
		t.Errorf("invented image path: %d", code)
	}

	// A kids profile sees only what's rated within its ceilings: 949 is G,
	// 100 is PG, the series has no rating. Before any rating is fetched, it
	// sees nothing.
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":0}`)
	var kid struct{ ID string }
	json.Unmarshal([]byte(body), &kid)
	if code, body := post(t, srv, "/api/v1/profiles/"+kid.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate kid: %d %s", code, body)
	}
	out.Items = nil
	if code := get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie&availability=all", &out); code != 200 || len(out.Items) != 0 {
		t.Errorf("kids discover, nothing rated yet: %d %+v", code, out.Items)
	}
	keeper := ratings.NewKeeper(func() ratings.Source { return ratings.TMDB{Source: s} }, st,
		slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 0)
	if err := keeper.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	out.Items = nil
	if code := get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie&availability=all", &out); code != 200 ||
		len(out.Items) != 1 || out.Items[0].ID != "title_movie_tmdb_949" || out.Items[0].Availability != "available" {
		t.Errorf("kids discover: %d %+v", code, out.Items)
	}
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_949", nil); code != 200 {
		t.Errorf("kids title 949: %d", code)
	}
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_100", nil); code != 404 {
		t.Errorf("kids title 100: %d", code)
	}
	// The library: only item 3 (film 949); every other item is unrated.
	var page struct {
		Items      []struct{ ID string }
		TotalCount *int
	}
	if code := get(t, srv, "/api/v1/titles?kind=movie", &page); code != 200 || len(page.Items) != 1 ||
		page.Items[0].ID != "title_movie_tmdb_949" || page.TotalCount == nil || *page.TotalCount != 1 {
		t.Errorf("kids listing: %d %+v", code, page)
	}
}

// The upcoming list keeps the films not out yet when the server shows only
// released titles, marked upcoming; trending doesn't, and a film whose
// release isn't known yet stays out.
func TestDiscoverUpcoming(t *testing.T) {
	var st *store.Store
	s := fakeTMDB{}
	srv, _ := newServerWith(t, options{discovery: true, store: &st})
	ctx := context.Background()
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	st.SetTitlesShown(ctx, "released")
	lists := catalog.NewLists(func() tmdb.Source { return s }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 1)
	if err := lists.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: "777"}, map[string][]string{"US": {"G"}}, "2099-01-01", "", now)
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: "100"}, map[string][]string{"US": {"G"}}, "2099-01-01", "", now)
	var out struct {
		Items []struct {
			ID       string
			Upcoming bool
		}
	}
	if code := get(t, srv, "/api/v1/discover?list=upcoming&mediaKind=movie", &out); code != 200 ||
		len(out.Items) != 1 || out.Items[0].ID != "title_movie_tmdb_777" || !out.Items[0].Upcoming {
		t.Errorf("upcoming: %d %+v", code, out.Items)
	}
	out.Items = nil
	get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie", &out)
	for _, it := range out.Items {
		if it.ID == "title_movie_tmdb_100" || it.Upcoming {
			t.Errorf("trending keeps what isn't out: %+v", out.Items)
		}
	}
}

// A profile limited to some libraries sees only what they have: titles no
// library has are hidden from it everywhere (rule 42), not only titles of
// other libraries.
func TestLibraryLimitedSeesNoMissingTitles(t *testing.T) {
	var st *store.Store
	s := fakeTMDB{}
	srv, fake := newServerWith(t, options{discovery: true, store: &st})
	fake.partnerSeesAll = true // the second profile below
	ctx := context.Background()
	films := fmt.Sprintf("%032x", 0xf1)
	if err := st.PutCatalog(ctx, []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 3), Kind: "movie", Name: "Heat", SortName: "Heat", TMDB: "949", LibraryID: films},
	}, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	st.SetTitlesShown(ctx, "all")
	lists := catalog.NewLists(func() tmdb.Source { return s }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 1)
	if err := lists.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	discover := func() []string {
		t.Helper()
		var out struct{ Items []struct{ ID string } }
		if code := get(t, srv, "/api/v1/discover?list=trending&mediaKind=movie&availability=all", &out); code != 200 {
			t.Fatalf("discover: %d", code)
		}
		var ids []string
		for _, it := range out.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}
	// Every library: the missing film too.
	if got := strings.Join(discover(), ","); got != "title_movie_tmdb_949,title_movie_tmdb_100" {
		t.Fatalf("owner: %s", got)
	}

	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	if code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":["lib_`+films+`"]}`); code != 200 {
		t.Fatalf("limit: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}
	if got := strings.Join(discover(), ","); got != "title_movie_tmdb_949" {
		t.Errorf("limited, discover: %s", got)
	}
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_100", nil); code != 404 {
		t.Errorf("limited, the missing film's page: %d", code)
	}
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_949", nil); code != 200 {
		t.Errorf("limited, its library's film: %d", code)
	}
}

// A page of Discovery is full when the list has enough titles the profile
// may see: those left out (here, a genre the server leaves out) don't
// make it short, and its cursor goes on after the last one looked at.
func TestDiscoverFullPages(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{discovery: true, store: &st})
	ctx := context.Background()
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	st.SetTitlesShown(ctx, "all")
	var ids []string
	for i := 1; i <= 7; i++ {
		id := strconv.Itoa(i)
		genres := []int{18}
		if i == 2 || i == 3 || i == 5 {
			genres = []int{80} // left out
		}
		if err := st.PutTitles(ctx, []store.Title{{Kind: "movie", TMDB: id, Name: "Film " + id, ListGenres: genres}}, time.Now()); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := st.SetList(ctx, "popular", "movie", ids); err != nil {
		t.Fatal(err)
	}
	st.SetGenresLeftOut(ctx, store.GenresLeftOut{Movie: []int{80}})
	var pages []string
	path := "/api/v1/discover?list=popular&mediaKind=movie&limit=2"
	for range 4 {
		var out struct {
			Items      []struct{ ID string }
			NextCursor string
		}
		if code := get(t, srv, path, &out); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		var page []string
		for _, it := range out.Items {
			page = append(page, strings.TrimPrefix(it.ID, "title_movie_tmdb_"))
		}
		pages = append(pages, strings.Join(page, ","))
		if out.NextCursor == "" {
			break
		}
		path = "/api/v1/discover?list=popular&mediaKind=movie&limit=2&cursor=" + url.QueryEscape(out.NextCursor)
	}
	if got := strings.Join(pages, " | "); got != "1,4 | 6,7" {
		t.Errorf("pages: %s", got)
	}
}
