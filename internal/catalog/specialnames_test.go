package catalog

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
	"github.com/overfin/server/internal/tmdb"
)

// englishTitles is fakeTitles that also gives specials' English names,
// counting the asks.
type englishTitles struct {
	fakeTitles
	asked int
}

func (f *englishTitles) EnglishNamesByID(_ context.Context, series, season int) (map[int]string, error) {
	f.asked++
	return map[int]string{501: "Behind the Walls", 502: "The Old Ball and Chain", 503: "Free"}, nil
}

// A specials season kept without its English names, with a file of the
// library's: the next pass asks them once, and the file named for two of
// them takes their keys; asked again a pass later only after a day.
func TestSpecialNamesCatchUp(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(bytes.Repeat([]byte{3}, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	specials := store.Season{Number: 0, Name: "Épisodes spéciaux", Episodes: []store.Episode{
		{ID: 501, Number: 1, Name: "Dans les coulisses"}, {ID: 502, Number: 2, Name: "Le Boulet"}, {ID: 503, Number: 3, Name: "Libre"}}}
	if err := st.SetSeason(ctx, "2288", specials, time.Now()); err != nil {
		t.Fatal(err)
	}
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	n := func(i int) *int { return &i }
	if err := st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(0), Kind: "series", Name: "S", SortName: "s", TMDB: "2288"},
		{ID: id(1), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(0), SeasonNumber: n(0), EpisodeNumber: n(1), EpisodeNumberEnd: n(2),
			FileName: "Prison Break - S00E01-E02 - The Old Ball and Chain + Free WEBRip-1080p.mkv"},
	}, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.RefreshTitleKeys(ctx); err != nil {
		t.Fatal(err)
	}
	src := &englishTitles{}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	k := NewTitles(func() TitleSource { return src }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 0)
	k.now = func() time.Time { return now }
	if err := k.specialNames(ctx, src); err != nil {
		t.Fatal(err)
	}
	keys, err := st.TitleKeys(ctx, []string{id(1)})
	if err != nil || keys[id(1)] != "series/tmdb/2288/e502" || src.asked != 1 {
		t.Fatalf("after the catch-up: %v %v, asked %d", keys, err, src.asked)
	}
	// Found: not asked again.
	if err := k.specialNames(ctx, src); err != nil || src.asked != 1 {
		t.Fatalf("asked again: %d %v", src.asked, err)
	}
}

// orderedSpecials is a series shown in an order of its own whose specials
// group holds only TMDB's third special, numbered 1 there.
type orderedSpecials struct {
	orderedTitles
}

func (o *orderedSpecials) Title(ctx context.Context, kind string, id int) (*tmdb.Full, error) {
	f, err := o.orderedTitles.Title(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	f.Seasons = append([]tmdb.Season{{Number: 0, Name: "Specials", EpisodeCount: 3}}, f.Seasons...)
	return f, nil
}

func (o *orderedSpecials) ArrangedOrder(_ context.Context, _ int, id string) (*tmdb.ArrangedSeasons, error) {
	return &tmdb.ArrangedSeasons{Name: "Production", Seasons: map[int]*tmdb.SeasonFull{
		0: {Number: 0, Name: "Specials", Episodes: []tmdb.Episode{{ID: 503, Number: 1, Name: "Libre"}}},
		1: {Number: 1, Name: "Season 1", Episodes: []tmdb.Episode{{ID: 101, Number: 1, Name: "Un"}}},
	}}, nil
}

func (o *orderedSpecials) EnglishNamesByID(_ context.Context, series, season int) (map[int]string, error) {
	return map[int]string{501: "Behind the Walls", 502: "The Old Ball and Chain", 503: "Free"}, nil
}

// In an order of the series' own, a special keeps its own English name,
// not that of TMDB's special of the same number.
func TestArrangedSpecialsEnglishNames(t *testing.T) {
	ctx := context.Background()
	box, _ := seal.New(bytes.Repeat([]byte{9}, 32))
	st, err := store.Open(ctx, storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id := func(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }
	one := 1
	if err := st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399"},
		{ID: id(2), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(1), SeasonNumber: &one, EpisodeNumber: &one},
	}, 1); err != nil {
		t.Fatal(err)
	}
	src := &orderedSpecials{}
	k := NewTitles(func() TitleSource { return src }, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, 0)
	if err := k.ChooseOrder(ctx, 1399, "abc"); err != nil {
		t.Fatal(err)
	}
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	eps, _, err := st.MatchSeasonOf(ctx, "1399", 0)
	if err != nil || len(eps) != 1 || eps[0].ID != 503 || eps[0].NameEn != "Free" {
		t.Fatalf("specials kept: %+v %v", eps, err)
	}
}
