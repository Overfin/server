package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// With only the library's titles shown, a search shows the people
// in the cast of one of the library's titles. For a profile limited to
// another library, that title is hidden: its cast must not tell it's there.
func TestSearchPeopleOfHiddenTitle(t *testing.T) {
	var st *store.Store
	src := &fakePeople{}
	srv, _ := newServerWith(t, options{store: &st, tmdb: src})
	ctx := context.Background()
	films, kids := fmt.Sprintf("%032x", 0xf1), fmt.Sprintf("%032x", 0xf2)
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: fmt.Sprintf("%032x", 1), Kind: "movie", Name: "Escape Plan", SortName: "e", TMDB: "949", LibraryID: films},
		{ID: fmt.Sprintf("%032x", 2), Kind: "movie", Name: "Bluey", SortName: "b", TMDB: "950", LibraryID: kids},
	}, 1)
	st.RefreshTitleKeys(ctx)
	st.SetCatalogState(ctx, store.CatalogState{Pass: 1})
	cast, _ := json.Marshal(store.TitleDetails{Cast: []store.CastMember{{TMDB: "1245", Name: "Sly"}}})
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "949", Name: "Évasion"}, cast, time.Now())
	st.SetTitlesShown(ctx, "library")

	// The owner, who sees every title, finds Sly.
	var all struct{ People []struct{ ID string } }
	if code, body := post(t, srv, "/api/v1/search", `{"query":"evasion"}`); code != 200 || json.Unmarshal([]byte(body), &all) != nil || len(all.People) != 1 {
		t.Fatalf("the owner's search: %d %s", code, body)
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
	var res struct {
		Titles []struct{ ID string }
		People []struct{ ID string }
	}
	code, body = post(t, srv, "/api/v1/search", `{"query":"evasion"}`)
	if code != 200 || json.Unmarshal([]byte(body), &res) != nil {
		t.Fatalf("search: %d %s", code, body)
	}
	if len(res.Titles) != 0 {
		t.Fatalf("the hidden film was found: %s", body)
	}
	if len(res.People) != 0 {
		t.Errorf("the limited profile's search shows %v, in the cast of a film hidden from it only: %s", res.People, body)
	}
}
