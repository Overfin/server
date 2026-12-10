package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/overfin/server/internal/store"
)

// A profile limited to a library finds its titles though another library
// has more than a search shows that match better.
func TestSearchLimitedProfile(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	ctx := context.Background()
	films, kids := fmt.Sprintf("%032x", 0xf1), fmt.Sprintf("%032x", 0xf2)
	var items []store.CatalogItem
	for i := 1; i <= 35; i++ {
		items = append(items, store.CatalogItem{ID: fmt.Sprintf("%032x", i), Kind: "movie", Name: fmt.Sprintf("Star %02d", i),
			SortName: fmt.Sprint(i), TMDB: fmt.Sprint(1000 + i), LibraryID: films})
	}
	for i := 1; i <= 3; i++ {
		items = append(items, store.CatalogItem{ID: fmt.Sprintf("%032x", 100+i), Kind: "movie", Name: fmt.Sprintf("A star for kids %d", i),
			SortName: fmt.Sprint(100 + i), TMDB: fmt.Sprint(2000 + i), LibraryID: kids})
	}
	if err := st.PutCatalog(ctx, items, 1); err != nil {
		t.Fatal(err)
	}
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	count := func() int {
		t.Helper()
		var res struct{ Titles []struct{ ID string } }
		code, body := post(t, srv, "/api/v1/search", `{"query":"star"}`)
		if code != 200 {
			t.Fatalf("search: %d %s", code, body)
		}
		json.Unmarshal([]byte(body), &res)
		return len(res.Titles)
	}
	if n := count(); n != 30 {
		t.Errorf("the owner's search: %d titles, want 30", n)
	}
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid"}`)
	var kid struct{ ID string }
	json.Unmarshal([]byte(body), &kid)
	if code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+kid.ID, `{"libraries":["lib_`+kids+`"]}`); code != 200 {
		t.Fatalf("limit: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/profiles/"+kid.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}
	if n := count(); n != 3 {
		t.Errorf("the limited profile's search: %d titles, want 3", n)
	}
}
