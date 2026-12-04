package admin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// Identification: the library's titles, suspects first and why; TMDB
// searched by kind; a title fixed, confirmed, given back the title
// Overfin matched it to.
func TestIdentification(t *testing.T) {
	ctx := context.Background()
	p, b, db, _ := signedInPanel(t)
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	db.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(0), Kind: "movie", Name: "Heat", SortName: "a", TMDB: "949", FolderName: "Heat (1995)"},
		{ID: id(1), Kind: "movie", Name: "L'Odyssée", SortName: "b", TMDB: "1368337", FolderName: "The Swedish Connection (2026)"},
	}, 1)
	db.RefreshTitleKeys(ctx)
	db.PutTitles(ctx, []store.Title{{Kind: "movie", TMDB: "949", Name: "Heat", Year: 1995},
		{Kind: "movie", TMDB: "1368337", Name: "L'Odyssée", Year: 2026}}, time.Now())
	retitled := 0
	p.OnRetitled = func() { retitled++ }
	p.SearchTMDB = func(_ context.Context, q string) ([]tmdb.Title, error) {
		return []tmdb.Title{{TMDBID: 1261188, Kind: "movie", Name: "The Swedish Connection", Year: 2026, Language: "sv", Poster: "/swedish123.jpg"},
			{TMDBID: 5, Kind: "series", Name: "A series"}}, nil
	}

	var list struct {
		Items []struct {
			ItemID, TMDB string
			Overridden   bool
			Reasons      []struct{ Code string }
		}
		Suspects int
	}
	json.Unmarshal(b.do("GET", "/admin/api/identification", "", nil).Body.Bytes(), &list)
	if len(list.Items) != 2 || list.Suspects != 1 || list.Items[0].ItemID != id(1) || list.Items[0].Reasons[0].Code != "name" ||
		len(list.Items[1].Reasons) != 0 {
		t.Fatalf("list: %+v", list)
	}

	rec := b.do("POST", "/admin/api/identification/search", `{"query":"swedish connection","kind":"movie"}`, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"tmdb":"1261188"`) || strings.Contains(rec.Body.String(), "A series") ||
		!strings.Contains(rec.Body.String(), `"poster":"/admin/api/posters/tmdbart_poster_swedish123_jpg"`) {
		t.Errorf("search: %d %s", rec.Code, rec.Body)
	}

	if rec := b.do("PUT", "/admin/api/identification/"+id(1), `{"tmdb":"1261188"}`, nil); rec.Code != 204 || retitled != 1 {
		t.Fatalf("identify: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(b.do("GET", "/admin/api/identification", "", nil).Body.Bytes(), &list)
	if list.Suspects != 0 {
		t.Errorf("after the fix: %+v", list)
	}
	for _, it := range list.Items {
		if it.ItemID == id(1) && (it.TMDB != "1261188" || !it.Overridden) {
			t.Errorf("fixed: %+v", it)
		}
	}
	if rec := b.do("DELETE", "/admin/api/identification/"+id(1), "", nil); rec.Code != 204 {
		t.Errorf("undo: %d", rec.Code)
	}
	if o, _ := db.Overrides(ctx); len(o) != 0 {
		t.Errorf("overrides left: %v", o)
	}
	// Not found, in words.
	for _, path := range []string{"/admin/api/identification/not-an-id", "/admin/api/identification/" + strings.Repeat("f", 32)} {
		if rec := b.do("DELETE", path, "", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), `"detail":"No such title in the libraries"`) {
			t.Errorf("undo %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	for _, bad := range []struct{ path, body string }{
		{"/admin/api/identification/" + id(1), `{"tmdb":"0"}`},
		{"/admin/api/identification/" + id(1), `{"tmdb":"12a"}`},
		{"/admin/api/identification/" + id(1), `{"tmdb":"012"}`},
		{"/admin/api/identification/not-an-id", `{"tmdb":"12"}`},
	} {
		if rec := b.do("PUT", bad.path, bad.body, nil); rec.Code != 400 {
			t.Errorf("%s %s: %d", bad.path, bad.body, rec.Code)
		}
	}
	if rec := b.do("PUT", "/admin/api/identification/"+strings.Repeat("f", 32), `{"tmdb":"12"}`, nil); rec.Code != 404 {
		t.Errorf("unknown item: %d", rec.Code)
	}
}

// A title Overfin matched without being sure comes first, with why and
// the candidates it weighed.
func TestIdentificationUnsureMatch(t *testing.T) {
	ctx := context.Background()
	_, b, db, _ := signedInPanel(t)
	id := strings.Repeat("0", 31) + "a"
	db.PutCatalog(ctx, []store.CatalogItem{{ID: id, Kind: "series", Name: "19-2", SortName: "a", FolderName: "19-2"}}, 1)
	db.RefreshTitleKeys(ctx)
	db.SetMatch(ctx, id, store.Match{TMDB: "38527", Reasons: []store.MatchReason{{Code: "several", Text: "Several fit."}},
		Candidates: []store.MatchCandidate{{TMDB: "38527", Name: "19-2", Year: 2011}, {TMDB: "61546", Name: "19-2", Year: 2014}}},
		"19-2", "", time.Now())
	var list struct {
		Items []struct {
			TMDB       string
			Reasons    []struct{ Code string }
			Candidates []struct{ TMDB string }
		}
		Suspects int
	}
	json.Unmarshal(b.do("GET", "/admin/api/identification", "", nil).Body.Bytes(), &list)
	if list.Suspects != 1 || list.Items[0].TMDB != "38527" || list.Items[0].Reasons[0].Code != "several" || len(list.Items[0].Candidates) != 2 {
		t.Fatalf("list: %+v", list)
	}
	// Fixed by hand: no longer in doubt.
	if rec := b.do("PUT", "/admin/api/identification/"+id, `{"tmdb":"38527"}`, nil); rec.Code != 204 {
		t.Fatalf("confirm: %d", rec.Code)
	}
	list.Items = nil
	json.Unmarshal(b.do("GET", "/admin/api/identification", "", nil).Body.Bytes(), &list)
	if list.Suspects != 0 || len(list.Items[0].Candidates) != 0 {
		t.Errorf("after: %+v", list)
	}
}

func TestSeriesOrders(t *testing.T) {
	ctx := context.Background()
	p, b, db, _ := signedInPanel(t)
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	num := func(i int) *int { return &i }
	db.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(0), Kind: "series", Name: "F", SortName: "f", TMDB: "615"},
		{ID: id(1), Kind: "episode", Name: "F S01E01", SortName: "a", SeriesID: id(0), SeasonNumber: num(1), EpisodeNumber: num(1)},
		{ID: id(2), Kind: "episode", Name: "F S01E02", SortName: "b", SeriesID: id(0), SeasonNumber: num(1), EpisodeNumber: num(2)},
		{ID: id(3), Kind: "movie", Name: "M", SortName: "m", TMDB: "949"},
	}, 1)
	db.RefreshTitleKeys(ctx)
	db.SetSeason(ctx, "615", store.Season{Number: 1, Name: "S", Episodes: []store.Episode{{ID: 100, Number: 1, Name: "A"}, {ID: 101, Number: 2, Name: "B"}}}, time.Now())
	season := func(names ...string) *tmdb.SeasonFull {
		se := &tmdb.SeasonFull{Number: 1}
		for i, n := range names {
			se.Episodes = append(se.Episodes, tmdb.Episode{ID: 100 + i, Number: i + 1, Name: n})
		}
		return se
	}
	p.ReadSeriesOrders = func(_ context.Context, n int) ([]catalog.SeriesOrder, error) {
		if n != 615 {
			return nil, tmdb.ErrNotFound
		}
		return []catalog.SeriesOrder{
			{Seasons: map[int]*tmdb.SeasonFull{1: season("A", "B", "C")}},
			{ID: "aa", Name: "Short", Type: 3, Seasons: map[int]*tmdb.SeasonFull{1: season("Space Pilot")}},
		}, nil
	}
	var chosen []string
	p.ChooseSeriesOrder = func(_ context.Context, n int, group string) error {
		if group == "gone" {
			return tmdb.ErrNotFound
		}
		chosen = append(chosen, group)
		return nil
	}
	rec := b.do("GET", "/admin/api/identification/"+id(0)+"/orders", "", nil)
	var got struct {
		Current  string
		Episodes int
		Unplaced int
		Orders   []struct {
			ID  string
			Has int
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got.Episodes != 2 || got.Unplaced != 0 || len(got.Orders) != 2 || got.Orders[0].ID != "" || got.Orders[0].Has != 2 ||
		got.Orders[1].ID != "aa" || got.Orders[1].Has != 1 {
		t.Errorf("%+v", got)
	}
	if rec := b.do("PUT", "/admin/api/identification/"+id(0)+"/order", `{"group":"aa"}`, nil); rec.Code != 204 || len(chosen) != 1 || chosen[0] != "aa" {
		t.Errorf("choose: %d %s %v", rec.Code, rec.Body, chosen)
	}
	if rec := b.do("PUT", "/admin/api/identification/"+id(0)+"/order", `{"group":""}`, nil); rec.Code != 204 || chosen[1] != "" {
		t.Errorf("TMDB's own: %d %s %v", rec.Code, rec.Body, chosen)
	}
	for _, bad := range []string{`{"group":"../x"}`, `{"group":"AA"}`, `{"other":"aa"}`, `nope`} {
		if rec := b.do("PUT", "/admin/api/identification/"+id(0)+"/order", bad, nil); rec.Code != 400 {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	if rec := b.do("PUT", "/admin/api/identification/"+id(3)+"/order", `{"group":"aa"}`, nil); rec.Code != 404 {
		t.Errorf("a film: %d", rec.Code)
	}
	if rec := b.do("GET", "/admin/api/identification/"+id(9)+"/orders", "", nil); rec.Code != 404 {
		t.Errorf("no such series: %d", rec.Code)
	}
}
