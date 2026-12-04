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
)

// englishTitles is fakeTitles that also gives specials' English names,
// counting the asks.
type englishTitles struct {
	fakeTitles
	asked int
}

func (f *englishTitles) EnglishNames(_ context.Context, series, season int) (map[int]string, error) {
	f.asked++
	return map[int]string{1: "Behind the Walls", 2: "The Old Ball and Chain", 3: "Free"}, nil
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
