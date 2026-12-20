package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// The site's categories: listed in the account's language, their titles
// listed like a library's, and with the profile's own limits.
func TestCategoriesListing(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	films, other := fmt.Sprintf("%032x", 0xf1), fmt.Sprintf("%032x", 0xf2)
	var items []store.CatalogItem
	for i := 1; i <= 4; i++ {
		it := store.CatalogItem{ID: fmt.Sprintf("%032x", i), Kind: "movie", Name: fmt.Sprint(i), SortName: fmt.Sprint(i), LibraryID: films}
		if i == 4 {
			it.LibraryID, it.TMDB = other, "4"
		}
		items = append(items, it)
	}
	if err := st.PutCatalog(ctx, items, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "4", Name: "4", Keywords: []string{"Noël"}}, []byte(`{}`), time.Now())
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})

	var empty struct {
		Items     []struct{ ID string }
		Libraries bool
	}
	if code := get(t, srv, "/api/v1/categories", &empty); code != 200 || len(empty.Items) != 0 || !empty.Libraries {
		t.Errorf("none yet: %d %+v", code, empty)
	}
	xmas := &store.Category{Names: map[string]string{"en": "Christmas", "fr": "Noël"}, Rules: store.CategoryRules{Tags: []string{"noël"}}, Home: true}
	inFilms := &store.Category{Names: map[string]string{"en": "Films"}, Rules: store.CategoryRules{Libraries: []string{films}}}
	st.SaveCategory(ctx, xmas)
	st.SaveCategory(ctx, inFilms)
	st.SetLibrariesShown(ctx, false)

	code, body := getAs(t, srv, subject, "/api/v1/categories")
	if code != 200 || body != `{"items":[{"id":"`+xmas.ID+`","name":"Christmas","home":true},{"id":"`+inFilms.ID+`","name":"Films","home":false}],"libraries":false}`+"\n" {
		t.Errorf("categories: %d %s", code, body)
	}
	ids := func(path string) []string {
		t.Helper()
		var page struct{ Items []struct{ ID string } }
		if code := get(t, srv, path, &page); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		var out []string
		for _, it := range page.Items {
			out = append(out, strings.TrimPrefix(strings.TrimLeft(strings.TrimPrefix(it.ID, "title_item_"), "0"), "title_movie_tmdb_"))
		}
		return out
	}
	if got := ids("/api/v1/titles?kind=movie&category=" + xmas.ID); strings.Join(got, ",") != "4" {
		t.Errorf("christmas: %v", got)
	}
	if got := ids("/api/v1/titles?kind=movie&category=" + inFilms.ID); strings.Join(got, ",") != "1,2,3" {
		t.Errorf("films: %v", got)
	}
	for path, want := range map[string]int{
		"/api/v1/titles?kind=movie&category=cat_x":                          400,
		"/api/v1/titles?kind=movie&category=cat_" + strings.Repeat("a", 26): 404,
		"/api/v1/genres?category=" + xmas.ID:                                200,
		"/api/v1/categories?x=1":                                            400,
	} {
		if code := get(t, srv, path, nil); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
}

// A profile limited to categories sees only their titles, and nothing no
// library has; the owner sets it like libraries, and a deleted category no
// longer counts.
func TestProfileLimitedToCategories(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	var items []store.CatalogItem
	for i := 1; i <= 3; i++ {
		it := store.CatalogItem{ID: fmt.Sprintf("%032x", i), Kind: "movie", Name: fmt.Sprint(i), SortName: fmt.Sprint(i), LibraryID: fmt.Sprintf("%032x", 0xf1)}
		if i == 3 {
			it.TMDB = "3"
		}
		items = append(items, it)
	}
	st.PutCatalog(ctx, items, 1)
	st.RefreshTitleKeys(ctx)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "3", Name: "3", Keywords: []string{"Noël"}}, []byte(`{}`), time.Now())
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	xmas := &store.Category{Names: map[string]string{"en": "Christmas"}, Rules: store.CategoryRules{Tags: []string{"noël"}}}
	st.SaveCategory(ctx, xmas)
	films := &store.Category{Names: map[string]string{"en": "Films"}, Rules: store.CategoryRules{Kinds: []string{"movie"}}}
	st.SaveCategory(ctx, films)

	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner","categories":["cat_`+strings.Repeat("a", 26)+`"]}`)
	if code != 400 {
		t.Errorf("unknown category: %d %s", code, body)
	}
	code, body = post(t, srv, "/api/v1/profiles", `{"name":"Partner","categories":["`+xmas.ID+`"]}`)
	if code != 201 || !strings.Contains(body, `"categories":["`+xmas.ID+`"]`) {
		t.Fatalf("create: %d %s", code, body)
	}
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`)
	var page struct{ Items []struct{ ID string } }
	get(t, srv, "/api/v1/titles?kind=movie", &page)
	if len(page.Items) != 1 || !strings.HasSuffix(page.Items[0].ID, "3") {
		t.Errorf("limited: %+v", page.Items)
	}
	// Its menu shows its category alone.
	var cats struct{ Items []struct{ Name string } }
	get(t, srv, "/api/v1/categories", &cats)
	if len(cats.Items) != 1 || cats.Items[0].Name != "Christmas" {
		t.Errorf("categories shown: %+v", cats.Items)
	}
	if code := get(t, srv, fmt.Sprintf("/api/v1/titles/title_item_%032x", 1), nil); code != 404 {
		t.Errorf("a title outside: %d", code)
	}
	// A category it isn't shown is answered as one that isn't there.
	if code := get(t, srv, "/api/v1/titles?kind=movie&category="+films.ID, nil); code != 404 {
		t.Errorf("a category outside: %d", code)
	}
	// Its category deleted: nothing, until the owner chooses again.
	st.DeleteCategory(ctx, xmas.ID)
	get(t, srv, "/api/v1/titles?kind=movie", &page)
	if len(page.Items) != 0 {
		t.Errorf("after the category went: %+v", page.Items)
	}
}

// A title's similar titles: those a library has first, then, when the
// operator shows titles no library has on the home page, the others.
func TestSimilarTitles(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	now := time.Now()
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 1), Kind: "movie", Name: "Heat", SortName: "heat", TMDB: "949", LibraryID: fmt.Sprintf("%032x", 0xf1)},
		{ID: fmt.Sprintf("%032x", 2), Kind: "movie", Name: "Collateral", SortName: "collateral", TMDB: "1538", LibraryID: fmt.Sprintf("%032x", 0xf1)},
	}, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	st.PutTitles(ctx, []store.Title{{Kind: "movie", TMDB: "13", Name: "Missing one", Year: 2000}, {Kind: "movie", TMDB: "1538", Name: "Collateral", Year: 2004}}, now)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "949", Name: "Heat", Year: 1995}, []byte(`{"similar":["13","1538"]}`), now)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "1538", Name: "Collateral", Year: 2004}, []byte(`{}`), now)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "13", Name: "Missing one", Year: 2000}, []byte(`{}`), now)
	st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: "13"}, nil, "2000-01-01", "2000-06-01", now)

	names := func() []string {
		t.Helper()
		var page struct{ Items []struct{ Name string } }
		if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_949/similar", &page); code != 200 {
			t.Fatalf("similar: %d", code)
		}
		var out []string
		for _, it := range page.Items {
			out = append(out, it.Name)
		}
		return out
	}
	if got := names(); strings.Join(got, ",") != "Collateral" {
		t.Errorf("library only: %v", got)
	}
	st.SetHomeMissing(ctx, true)
	if got := names(); strings.Join(got, ",") != "Collateral,Missing one" {
		t.Errorf("with titles no library has: %v", got)
	}
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_1538/similar", nil); code != 200 {
		t.Errorf("none: %d", code)
	}
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_999999/similar", nil); code != 404 {
		t.Errorf("unknown title: %d", code)
	}
}

// Recommendations follow what the profile watches; children's content
// comes with the profile's own "Contenu pour enfants".
func TestRecommended(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	now := time.Now()
	lib := fmt.Sprintf("%032x", 0xf1)
	films := []struct {
		tmdb, name string
		genre      int
		rating     string
	}{{"1", "Heat", 80, "R"}, {"2", "Collateral", 80, "R"}, {"3", "Notting Hill", 10749, "PG-13"}, {"4", "Bluey film", 10751, "G"}}
	var items []store.CatalogItem
	for i, f := range films {
		items = append(items, store.CatalogItem{ID: fmt.Sprintf("%032x", i+1), Kind: "movie", Name: f.name, SortName: f.name, TMDB: f.tmdb, LibraryID: lib})
	}
	st.PutCatalog(ctx, items, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	for _, f := range films {
		st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: f.tmdb, Name: f.name, Genres: []store.TitleGenre{{ID: f.genre, Name: "g"}}}, []byte(`{}`), now)
		st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: f.tmdb}, map[string][]string{"US": {f.rating}}, "2000-01-01", "2000-01-01", now)
	}
	names := func() []string {
		t.Helper()
		var page struct{ Items []struct{ Name string } }
		if code := get(t, srv, "/api/v1/titles/recommended", &page); code != 200 {
			t.Fatalf("recommended: %d", code)
		}
		var out []string
		for _, it := range page.Items {
			out = append(out, it.Name)
		}
		return out
	}
	// Watched Heat: Collateral (crime) first; Heat itself not again.
	owner := ownerID(t, srv)
	st.RecordPlay(ctx, owner, "movie/tmdb/1", items[0].ID, 0, true, now)
	got := names()
	if len(got) == 0 || got[0] != "Collateral" || slices.Contains(got, "Heat") {
		t.Errorf("after Heat: %v", got)
	}
	// No kids profile, no wish: no kids title.
	if slices.Contains(got, "Bluey film") {
		t.Errorf("a kids title without the wish: %v", got)
	}
	// The profile's own choice.
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+owner, `{"kidsTitles":true}`); code != 200 || !strings.Contains(body, `"kidsTitles":true`) {
		t.Fatalf("switch on: %d %s", code, body)
	}
	if got := names(); !slices.Contains(got, "Bluey film") {
		t.Errorf("with the switch on: %v", got)
	}
	// A kids profile in the account changes nothing for the others' own
	// recommendations: only their own "Contenu pour enfants" does.
	put(t, srv, "PATCH", "/api/v1/profiles/"+owner, `{"kidsTitles":null}`)
	post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":8}`)
	if got := names(); slices.Contains(got, "Bluey film") {
		t.Errorf("with a kids profile, switch off: %v", got)
	}
	if code := get(t, srv, "/api/v1/titles/recommended?scope=recent", nil); code != 200 {
		t.Errorf("recent: %d", code)
	}
	if code := get(t, srv, "/api/v1/titles/recommended?scope=x", nil); code != 400 {
		t.Errorf("bad scope: %d", code)
	}
}

// Recommendations come page by page, as long as the list goes: each
// title once, in the order of the whole list, the cursor bound to its
// query.
func TestRecommendedPages(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	now := time.Now()
	lib := fmt.Sprintf("%032x", 0xf2)
	var items []store.CatalogItem
	for i := range 7 {
		name := fmt.Sprintf("Film %d", i)
		items = append(items, store.CatalogItem{ID: fmt.Sprintf("%032x", i+1), Kind: "movie", Name: name, SortName: name, TMDB: strconv.Itoa(i + 1), LibraryID: lib})
	}
	st.PutCatalog(ctx, items, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	for _, it := range items {
		st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: it.TMDB, Name: it.Name, Genres: []store.TitleGenre{{ID: 18, Name: "g"}}}, []byte(`{}`), now)
		st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: it.TMDB}, map[string][]string{"US": {"R"}}, "2000-01-01", "2000-01-01", now)
	}
	type page struct {
		Items      []struct{ Name string }
		NextCursor string
	}
	var whole page
	if code := get(t, srv, "/api/v1/titles/recommended?limit=50", &whole); code != 200 || len(whole.Items) != 7 || whole.NextCursor != "" {
		t.Fatalf("whole list: %d %+v", code, whole)
	}
	var paged []string
	path := "/api/v1/titles/recommended?limit=3"
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("no end to the pages")
		}
		var p page
		if code := get(t, srv, path, &p); code != 200 || len(p.Items) > 3 {
			t.Fatalf("%s: %d %+v", path, code, p)
		}
		for _, it := range p.Items {
			paged = append(paged, it.Name)
		}
		if p.NextCursor == "" {
			break
		}
		path = "/api/v1/titles/recommended?limit=3&cursor=" + url.QueryEscape(p.NextCursor)
	}
	var want []string
	for _, it := range whole.Items {
		want = append(want, it.Name)
	}
	if !slices.Equal(paged, want) {
		t.Errorf("pages %v, whole list %v", paged, want)
	}
	// A cursor goes with its own query only.
	var first page
	get(t, srv, "/api/v1/titles/recommended?limit=3", &first)
	if code := get(t, srv, "/api/v1/titles/recommended?scope=recent&limit=3&cursor="+url.QueryEscape(first.NextCursor), nil); code != 400 {
		t.Errorf("a cursor of another query: %d", code)
	}
	if code := get(t, srv, "/api/v1/titles/recommended?cursor=nonsense", nil); code != 400 {
		t.Errorf("a made-up cursor: %d", code)
	}
}

// Recommendations and similar titles keep to each profile's limits: a
// kids profile's age, a profile's categories and its template's, for
// titles a library has and those it hasn't.
func TestLimitsInRecommendedAndSimilar(t *testing.T) {
	var st *store.Store
	var tmpl string
	srv, _ := newServerWith(t, options{store: &st, template: &tmpl})
	ctx := context.Background()
	now := time.Now()
	lib := fmt.Sprintf("%032x", 0xf1)
	films := []struct {
		tmdb, name, rating string
		have               bool
	}{
		{"1", "Heat", "R", true}, {"2", "Bluey film", "G", true}, {"3", "Collateral", "R", true},
		{"4", "Paddington", "PG", true}, {"5", "Missing kids", "G", false}, {"6", "Missing adult", "R", false},
	}
	var items []store.CatalogItem
	for i, f := range films {
		if f.have {
			it := store.CatalogItem{ID: fmt.Sprintf("%032x", i+1), Kind: "movie", Name: f.name, SortName: f.name, TMDB: f.tmdb, LibraryID: lib}
			items = append(items, it)
		}
	}
	st.PutCatalog(ctx, items, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	for _, f := range films {
		st.PutTitles(ctx, []store.Title{{Kind: "movie", TMDB: f.tmdb, Name: f.name, Year: 2000}}, now)
		st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: f.tmdb, Name: f.name, Year: 2000,
			Genres: []store.TitleGenre{{ID: 10751, Name: "Family"}}, Keywords: family(f.rating)}, []byte(`{"similar":["1","3","4","5","6"]}`), now)
		st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: f.tmdb}, map[string][]string{"US": {f.rating}}, "2000-01-01", "2000-01-01", now)
	}
	st.SetHomeMissing(ctx, true)
	names := func(path string) []string {
		t.Helper()
		var page struct{ Items []struct{ Name string } }
		if code := get(t, srv, path, &page); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		var out []string
		for _, it := range page.Items {
			out = append(out, it.Name)
		}
		slices.Sort(out)
		return out
	}
	check := func(who string, similar, recommended []string) {
		t.Helper()
		if got := names("/api/v1/titles/title_movie_tmdb_2/similar"); !slices.Equal(got, similar) {
			t.Errorf("%s, similar: %v, want %v", who, got, similar)
		}
		if got := names("/api/v1/titles/recommended?limit=50"); !slices.Equal(got, recommended) {
			t.Errorf("%s, recommended: %v, want %v", who, got, recommended)
		}
	}
	owner := ownerID(t, srv)
	put(t, srv, "PATCH", "/api/v1/profiles/"+owner, `{"kidsTitles":true}`)
	check("the owner", []string{"Collateral", "Heat", "Missing adult", "Missing kids", "Paddington"},
		[]string{"Bluey film", "Collateral", "Heat", "Paddington"})

	// A kids profile of 6: what's for 6 at most (PG counts as 8).
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":6}`)
	if code != 201 {
		t.Fatalf("kids profile: %d %s", code, body)
	}
	var kid struct{ ID string }
	json.Unmarshal([]byte(body), &kid)
	// The owner's PIN, asked too when coming back to it from the kid.
	if code, body := put(t, srv, "PUT", "/api/v1/profiles/"+owner+"/pin", `{"pin":"1234"}`); code != 204 {
		t.Fatalf("owner's PIN: %d %s", code, body)
	}
	post(t, srv, "/api/v1/profiles/"+kid.ID+"/activate", `{}`)
	check("the kids profile", []string{"Missing kids"}, []string{"Bluey film"})

	// A profile limited to a category: its titles only, none no library
	// has.
	family := &store.Category{Names: map[string]string{"en": "Family"}, Rules: store.CategoryRules{Tags: []string{"family"}}}
	st.SaveCategory(ctx, family)
	loggedInAgain(t, st, subject, time.Now())
	code, body = post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{"pin":"1234"}`)
	if code != 200 {
		t.Fatalf("back to the owner: %d %s", code, body)
	}
	code, body = post(t, srv, "/api/v1/profiles", `{"name":"Partner","categories":["`+family.ID+`"]}`)
	if code != 201 {
		t.Fatalf("partner: %d %s", code, body)
	}
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`)
	put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"kidsTitles":true}`)
	check("the partner", nil, []string{"Bluey film"})

	// The template's categories hold the owner too.
	if code, body := post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{"pin":"1234"}`); code != 200 {
		t.Fatalf("the owner again: %d %s", code, body)
	}
	all, err := st.Templates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tm := range all {
		if tm.ID == tmpl {
			if err := st.UpdateTemplate(ctx, tm.ID, store.Template{Name: tm.Name, MaxStreams: tm.MaxStreams, MaxProfiles: tm.MaxProfiles, ReserveStreams: tm.ReserveStreams, Categories: []string{family.ID}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	check("the owner, by the template", nil, []string{"Bluey film"})
}

// family is a film's keywords in these tests: "Family" for those rated G.
func family(rating string) []string {
	if rating == "G" {
		return []string{"Family"}
	}
	return nil
}

// "Not interested": the film leaves the profile's recommendations, the
// title page says so, and taking it back brings it back; only a film or a
// series; clearing the history forgets it.
func TestNotInterested(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	now := time.Now()
	lib := fmt.Sprintf("%032x", 0xf1)
	var items []store.CatalogItem
	for i, name := range []string{"Heat", "Collateral"} {
		items = append(items, store.CatalogItem{ID: fmt.Sprintf("%032x", i+1), Kind: "movie", Name: name, SortName: name, TMDB: strconv.Itoa(i + 1), LibraryID: lib})
	}
	st.PutCatalog(ctx, items, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	for i, it := range items {
		st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: strconv.Itoa(i + 1), Name: it.Name, Genres: []store.TitleGenre{{ID: 80, Name: "g"}}}, []byte(`{}`), now)
		st.SetTitleRatings(ctx, store.RatedTitle{Kind: "movie", TMDB: strconv.Itoa(i + 1)}, map[string][]string{"US": {"R"}}, "2000-01-01", "2000-01-01", now)
	}
	names := func() []string {
		t.Helper()
		var page struct{ Items []struct{ Name string } }
		if code := get(t, srv, "/api/v1/titles/recommended", &page); code != 200 {
			t.Fatalf("recommended: %d", code)
		}
		var out []string
		for _, it := range page.Items {
			out = append(out, it.Name)
		}
		return out
	}
	notInterested := func() bool {
		t.Helper()
		var title struct{ NotInterested bool }
		if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_2", &title); code != 200 {
			t.Fatalf("title: %d", code)
		}
		return title.NotInterested
	}
	if got := names(); !slices.Contains(got, "Collateral") || notInterested() {
		t.Fatalf("before: %v", got)
	}
	if code, _ := put(t, srv, "PUT", "/api/v1/titles/title_movie_tmdb_2/not-interested", ""); code != 204 {
		t.Fatalf("not interested: %d", code)
	}
	if got := names(); slices.Contains(got, "Collateral") || !slices.Contains(got, "Heat") || !notInterested() {
		t.Errorf("after: %v", got)
	}
	// Still everywhere else.
	var page struct{ Items []struct{ Name string } }
	get(t, srv, "/api/v1/titles?kind=movie", &page)
	if len(page.Items) != 2 {
		t.Errorf("the library: %+v", page.Items)
	}
	if code, _ := put(t, srv, "DELETE", "/api/v1/titles/title_movie_tmdb_2/not-interested", ""); code != 204 {
		t.Fatalf("taken back: %d", code)
	}
	if got := names(); !slices.Contains(got, "Collateral") || notInterested() {
		t.Errorf("taken back: %v", got)
	}
	// Clearing the history forgets it.
	owner := ownerID(t, srv)
	st.SetNotInterested(ctx, owner, "movie/tmdb/2", true, now)
	if err := st.ClearPersonal(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if notInterested() {
		t.Error("kept after the history was cleared")
	}
}
