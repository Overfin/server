package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// A profile limited to some libraries, with a tag hidden from it, sees
// only that.
func TestLibrariesAndHiddenTags(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	films, music := fmt.Sprintf("%032x", 0xf1), fmt.Sprintf("%032x", 0xf2)
	// Films 1 to 5 in the films library (5 tagged Horror on TMDB), 6 in
	// music; 7 isn't in the index at all.
	var items []store.CatalogItem
	for i := 1; i <= 6; i++ {
		it := store.CatalogItem{ID: fmt.Sprintf("%032x", i), Kind: "movie", Name: fmt.Sprint(i), SortName: fmt.Sprint(i), LibraryID: films}
		if i == 5 {
			it.TMDB = "5"
		}
		if i == 6 {
			it.LibraryID = music
		}
		items = append(items, it)
	}
	if err := st.PutCatalog(ctx, items, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "5", Name: "5", Keywords: []string{"Horror"}}, []byte(`{}`), time.Now())
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})

	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	if code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}
	for _, bad := range []string{`{"libraries":["lib_` + strings.Repeat("e", 32) + `"]}`, `{"blockedTags":[""]}`, `{"libraries":"x"}`} {
		if code, _ := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, bad); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	code, body = put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":["lib_`+films+`"],"blockedTags":["horror"]}`)
	if code != 200 || !strings.Contains(body, `"libraries":["lib_`+films+`"]`) || !strings.Contains(body, `"blockedTags":["horror"]`) {
		t.Fatalf("limit: %d %s", code, body)
	}
	if code, body := getAs(t, srv, subject, "/api/v1/tags"); code != 200 || body != `{"items":["Horror"]}`+"\n" {
		t.Errorf("tags: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}

	ids := func(path string) ([]string, *int) {
		t.Helper()
		var page struct {
			Items      []struct{ ID string }
			TotalCount *int
		}
		if code := get(t, srv, path, &page); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		var out []string
		for _, it := range page.Items {
			out = append(out, strings.TrimLeft(strings.TrimPrefix(it.ID, "title_item_"), "0"))
		}
		return out, page.TotalCount
	}
	// From the index: films 1 to 4, counted by Overfin.
	if got, total := ids("/api/v1/titles?kind=movie"); strings.Join(got, ",") != "1,2,3,4" || total == nil || *total != 4 {
		t.Errorf("index: %v %v", got, total)
	}
	var libs struct{ Items []struct{ ID string } }
	if get(t, srv, "/api/v1/libraries", &libs); len(libs.Items) != 1 || libs.Items[0].ID != "lib_"+films {
		t.Errorf("libraries: %+v", libs)
	}
	if code := get(t, srv, fmt.Sprintf("/api/v1/titles/title_item_%032x", 3), nil); code != 200 {
		t.Errorf("title 3: %d", code)
	}
	for _, id := range []string{"title_movie_tmdb_5", fmt.Sprintf("title_item_%032x", 6)} { // a hidden tag, another library
		if code := get(t, srv, "/api/v1/titles/"+id, nil); code != 404 {
			t.Errorf("%s: %d", id, code)
		}
	}

	// Tags hidden, every library: films no library has show only when
	// their keywords are known and none is hidden (store's TestTitlesTagFree:
	// one only listed stays hidden too).
	post(t, srv, "/api/v1/profiles/"+ownerID(t, srv)+"/activate", `{}`)
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":null,"blockedTags":["horror"]}`); code != 200 {
		t.Fatalf("tags only: %d %s", code, body)
	}
	now := time.Now()
	st.SetTitlesShown(ctx, "all")
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "100", Name: "Clean"}, []byte(`{}`), now)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "101", Name: "Scary", Keywords: []string{"HORROR"}}, []byte(`{}`), now)
	for _, id := range []string{"100", "101"} {
		if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_"+id, nil); code != 200 {
			t.Fatalf("film %s, as the owner: %d", id, code)
		}
	}
	post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`)
	for id, want := range map[string]int{"100": 200, "101": 404} {
		if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_"+id, nil); code != want {
			t.Errorf("film %s no library has, tags hidden: %d, want %d", id, code, want)
		}
	}

	// Every library again, and no tag: everything.
	post(t, srv, "/api/v1/profiles/"+ownerID(t, srv)+"/activate", `{}`)
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":null,"blockedTags":null}`); code != 200 ||
		strings.Contains(body, "libraries") || strings.Contains(body, "blockedTags") {
		t.Errorf("lift: %d %s", code, body)
	}
}

// Titles show TMDB's artwork, served only at paths Overfin keeps.
func TestArtworkOnTitles(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 3), Kind: "movie", Name: "Heat", SortName: "Heat", TMDB: "949"},
	}, 1)
	st.RefreshTitleKeys(ctx)
	st.SetArtwork(ctx, store.ArtworkTarget{Kind: "movie", TMDB: "949"}, map[string]map[string]string{
		"movie/tmdb/949": {"poster": "/heatposter1.jpg", "logo": "/heatlogo123.png"},
	}, time.Now())

	var it struct {
		Images struct {
			Primary   struct{ URL string }
			Logo      struct{ URL string }
			Backdrops []struct{ URL string }
		}
	}
	if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_949", &it); code != 200 {
		t.Fatalf("title: %d", code)
	}
	if it.Images.Primary.URL != "/api/v1/images/tmdbart_poster_heatposter1_jpg" || it.Images.Logo.URL != "/api/v1/images/tmdbart_logo_heatlogo123_png" {
		t.Errorf("artwork: %+v", it.Images)
	}
	// A path Overfin doesn't keep is refused before TMDB is asked.
	if code := get(t, srv, "/api/v1/images/tmdbart_poster_inventedpath_jpg", nil); code != 404 {
		t.Errorf("invented path: %d", code)
	}
}

// A title's rank, for a profile limited to some libraries, is its place
// among the titles it may see: one it may not see isn't counted, a title
// with two copies counts once; the owner sees the server's rank.
func TestRankAmongWhatAProfileSees(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	films, music := fmt.Sprintf("%032x", 0xf1), fmt.Sprintf("%032x", 0xf2)
	// Films ranked 1 to 4; 3 only in music; 2 in both.
	var items []store.CatalogItem
	ranks := map[string]store.TitleRank{}
	for i, lib := range []string{films, films, music, films, music} {
		tmdb := fmt.Sprint(i + 1)
		if i == 4 {
			tmdb = "2"
		}
		items = append(items, store.CatalogItem{ID: fmt.Sprintf("%032x", i+1), Kind: "movie", Name: tmdb, SortName: tmdb, TMDB: tmdb, LibraryID: lib})
		ranks["movie/tmdb/"+tmdb] = store.TitleRank{Kind: "movie", Rank: i + 1}
	}
	ranks["movie/tmdb/2"] = store.TitleRank{Kind: "movie", Rank: 2}
	st.PutCatalog(ctx, items, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	if err := st.SetTitleRanks(ctx, ranks); err != nil {
		t.Fatal(err)
	}
	rank := func(tmdb string) *int {
		t.Helper()
		var title struct{ Rank *int }
		if code := get(t, srv, "/api/v1/titles/title_movie_tmdb_"+tmdb, &title); code != 200 {
			t.Fatalf("film %s: %d", tmdb, code)
		}
		return title.Rank
	}
	if r := rank("4"); r == nil || *r != 4 {
		t.Errorf("the owner's rank of 4: %v", r)
	}
	owner := ownerID(t, srv)
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":["lib_`+films+`"]}`); code != 200 {
		t.Fatalf("limit: %d %s", code, body)
	}
	post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`)
	for tmdb, want := range map[string]int{"1": 1, "2": 2, "4": 3} {
		if r := rank(tmdb); r == nil || *r != want {
			t.Errorf("the partner's rank of %s: %v, want %d", tmdb, r, want)
		}
	}
	// Both libraries, by name: film 2's two copies count once.
	post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{}`)
	put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"libraries":["lib_`+films+`","lib_`+music+`"]}`)
	post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`)
	if r := rank("4"); r == nil || *r != 4 {
		t.Errorf("the partner's rank of 4 in both libraries: %v, want 4", r)
	}
	post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{}`)
	st.SetTitleRanks(ctx, nil)
	if r := rank("4"); r != nil {
		t.Errorf("no ranks: %v", *r)
	}
}

// The owner's tag list keeps to what the account's template lets it see:
// the tags of titles in its categories only.
func TestTagsKeepToTemplate(t *testing.T) {
	var st *store.Store
	var tmpl string
	srv, _ := newServerWith(t, options{store: &st, template: &tmpl})
	ctx := context.Background()
	films, music := fmt.Sprintf("%032x", 0xf1), fmt.Sprintf("%032x", 0xf2)
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 1), Kind: "movie", Name: "Heat", SortName: "Heat", TMDB: "1", LibraryID: films},
		{ID: fmt.Sprintf("%032x", 2), Kind: "movie", Name: "Concert", SortName: "Concert", TMDB: "2", LibraryID: music}}, 1)
	st.RefreshTitleKeys(ctx)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "1", Name: "Heat", Keywords: []string{"Heist"}}, []byte(`{}`), time.Now())
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "2", Name: "Concert", Keywords: []string{"Jazz"}}, []byte(`{}`), time.Now())
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	tags := func() []string {
		t.Helper()
		var page struct{ Items []string }
		if code := get(t, srv, "/api/v1/tags", &page); code != 200 {
			t.Fatalf("tags: %d", code)
		}
		return page.Items
	}
	if got := tags(); !slices.Equal(got, []string{"Heist", "Jazz"}) {
		t.Errorf("tags, the template unlimited: %v", got)
	}
	inFilms := &store.Category{Names: map[string]string{"en": "Films"}, Rules: store.CategoryRules{Libraries: []string{films}}}
	if err := st.SaveCategory(ctx, inFilms); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateTemplate(ctx, tmpl, store.Template{Name: "Test", MaxStreams: 100, MaxProfiles: 3, Categories: []string{inFilms.ID}}); err != nil {
		t.Fatal(err)
	}
	if got := tags(); !slices.Equal(got, []string{"Heist"}) {
		t.Errorf("tags, the template limited to films: %v", got)
	}
}
