package catalog

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
	"github.com/overfin/server/internal/tmdb"
)

// fakeDune is TMDB after merging Dune (2021, ID 400, IMDb tt2021) into ID
// 500; Dune (1984) is 841, IMDb tt1984. Film 600 is gone with no IMDb ID
// kept for it.
type fakeDune struct{ fakeMerged }

func (f *fakeDune) Title(_ context.Context, kind string, id int) (*tmdb.Full, error) {
	switch {
	case kind == "movie" && id == 500:
		return &tmdb.Full{Details: tmdb.Details{Title: tmdb.Title{TMDBID: 500, Kind: "movie", Name: "Dune", Year: 2021}}}, nil
	case kind == "movie" && id == 841:
		return &tmdb.Full{Details: tmdb.Details{Title: tmdb.Title{TMDBID: 841, Kind: "movie", Name: "Dune", Year: 1984}}}, nil
	}
	return nil, tmdb.ErrNotFound
}

func (f *fakeDune) FindAll(_ context.Context, source, id string) ([]tmdb.Named, error) {
	f.finds++
	switch {
	case source == "imdb" && id == "tt2021":
		return []tmdb.Named{{Kind: "movie", TMDB: 500}}, nil
	case source == "imdb" && id == "tt1984":
		return []tmdb.Named{{Kind: "movie", TMDB: 841}}, nil
	}
	return nil, nil
}

func openGoneStore(t *testing.T) *store.Store {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// The title that took over is found by the retired title's own IMDb ID,
// never by the file's: an admin's fix to Dune (2021), on a file matched
// to Dune (1984), moves to 2021's new ID, never to 1984. With no
// IMDb ID kept for the retired title, the fix stays where it was.
func TestRetireByTheTitlesOwnIMDb(t *testing.T) {
	st := openGoneStore(t)
	ctx := context.Background()
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "movie", Name: "Dune", SortName: "dune", TMDB: "841", IMDb: "tt1984", FolderName: "Dune"},
		{ID: id(2), Kind: "movie", Name: "Dune", SortName: "dune2", TMDB: "841", IMDb: "tt1984", FolderName: "Dune copy"},
	}, 1)
	at := time.Unix(1_700_000_000, 0)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "400", Name: "Dune", Year: 2021, IMDb: "tt2021"}, []byte(`{}`), at)
	st.SetTitleDetails(ctx, store.Title{Kind: "movie", TMDB: "600", Name: "Dune", Year: 2021}, []byte(`{}`), at)
	if err := st.SetOverride(ctx, id(1), "400", at); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOverride(ctx, id(2), "600", at); err != nil {
		t.Fatal(err)
	}
	src := &fakeDune{}
	k := NewTitles(func() TitleSource { return src }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 0)
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	o, _ := st.Overrides(ctx)
	if o[id(1)] != "500" {
		t.Errorf("the fix to Dune (2021): %q, want its new ID 500", o[id(1)])
	}
	if o[id(2)] != "600" {
		t.Errorf("a fix to a title with no IMDb ID kept: %q, want it left on 600", o[id(2)])
	}
	if now, gone, _ := st.GoneOf(ctx, "movie", "400"); !gone || now != "500" {
		t.Errorf("400: %q %v", now, gone)
	}
}

// Matched again by the index (Rematch), each copy keeps its own match: the
// one sure of a title gives the successor; one that finds nothing isn't
// made sure of it.
func TestRetireEachFileItsOwnMatch(t *testing.T) {
	st := openGoneStore(t)
	ctx := context.Background()
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "movie", Name: "Maa", SortName: "maa", TMDB: "100", FolderName: "Maa (2026) [tmdbid-200]"},
		{ID: id(2), Kind: "movie", Name: "Other", SortName: "other", TMDB: "100", FolderName: "Other Film (2019)"},
	}, 1)
	// Both matched to 100 before TMDB merged it.
	at := time.Unix(1_700_000_000, 0)
	st.SetMatch(ctx, id(1), store.Match{TMDB: "100", Sure: true}, "Maa (2026) [tmdbid-200]", "", at)
	st.SetMatch(ctx, id(2), store.Match{TMDB: "100", Sure: true}, "Other Film (2019)", "", at)
	src := &fakeMerged{}
	k := NewTitles(func() TitleSource { return src }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 0)
	var asked []string
	k.Rematch = func(ctx context.Context, items []string) error {
		asked = items
		if now, gone, _ := st.GoneOf(ctx, "movie", "100"); !gone || now != "" {
			t.Errorf("matched again before 100 was set aside: %q %v", now, gone)
		}
		st.SetMatch(ctx, id(1), store.Match{TMDB: "200", Sure: true}, "Maa (2026) [tmdbid-200]", "", at)
		st.SetMatch(ctx, id(2), store.Match{Reasons: []store.MatchReason{{Code: "weak", Text: "No title fits clearly."}}}, "Other Film (2019)", "", at)
		return nil
	}
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 {
		t.Errorf("matched again: %v", asked)
	}
	if now, gone, _ := st.GoneOf(ctx, "movie", "100"); !gone || now != "200" {
		t.Fatalf("100: %q %v", now, gone)
	}
	if m, ok, _ := st.MatchOf(ctx, id(1)); !ok || !m.Sure || m.TMDB != "200" {
		t.Errorf("the copy that found it: %+v", m)
	}
	if m, ok, _ := st.MatchOf(ctx, id(2)); !ok || m.Sure || m.TMDB == "200" || len(m.Reasons) == 0 {
		t.Errorf("the copy that found nothing: %+v", m)
	}
}

// A title TMDB doesn't know, fetched while the index matches files
// (Matching: under its lock), isn't retired then: retiring matches its
// files again, through that same lock. Fetched otherwise, it is.
func TestFetchWhileMatchingDoesntRetire(t *testing.T) {
	st := openGoneStore(t)
	ctx := context.Background()
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "movie", Name: "Maa", SortName: "maa", TMDB: "100", FolderName: "Maa (2026)"},
	}, 1)
	at := time.Unix(1_700_000_000, 0)
	st.SetMatch(ctx, id(1), store.Match{TMDB: "100", Sure: true}, "Maa (2026)", "", at)
	newTitles := func() (*Titles, *int) {
		k := NewTitles(func() TitleSource { return &fakeMerged{} }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 0)
		asked := 0
		k.Rematch = func(context.Context, []string) error { asked++; return nil }
		return k, &asked
	}
	k, asked := newTitles()
	if err := k.FetchTitle(Matching(ctx), "movie", "100"); err == nil {
		t.Fatal("found")
	}
	if *asked != 0 {
		t.Error("matched again while matching")
	}
	// Opened later (not matching), within the day TMDB's answer is
	// kept: retired then, not left for the titles' pass.
	k.FetchTitle(ctx, "movie", "100")
	if *asked != 1 {
		t.Errorf("not retired on the next fetch: matched again %d times", *asked)
	}
	k.FetchTitle(ctx, "movie", "100")
	if *asked != 1 {
		t.Errorf("retired twice: matched again %d times", *asked)
	}
	k, asked = newTitles()
	k.FetchTitle(ctx, "movie", "100")
	if *asked != 1 {
		t.Errorf("not retired otherwise: matched again %d times", *asked)
	}
}
