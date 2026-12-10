package catalog

import (
	"context"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/tmdb"
)

// An order gone from TMDB: its seasons are kept as they are, not written
// back as read now, so they aren't kept past Kept (TMDB's terms).
func TestGoneOrderNotKeptPastKept(t *testing.T) {
	st := keeperStore(t)
	ctx := context.Background()
	one := 1
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399"},
		{ID: id(2), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(1), SeasonNumber: &one, EpisodeNumber: &one},
	}, 1)
	t0 := time.Now()
	clock := t0
	src := &orderedTitles{}
	k := NewTitles(func() TitleSource { return src }, st, quiet(), time.Hour, 0)
	k.now = func() time.Time { return clock }
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if err := k.ChooseOrder(ctx, 1399, "abc"); err != nil {
		t.Fatal(err)
	}
	src.gone = true // TMDB's users deleted the order: its seasons can't be read again
	clock = t0.Add(130 * 24 * time.Hour)
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	clock = t0.Add(170 * 24 * time.Hour)
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if se, _ := st.SeasonByTMDB(ctx, "1399", 3); se != nil {
		t.Errorf("season 3 last read from TMDB at t0, still kept 170 days later (fetched_at says %s after t0)",
			se.FetchedAt.Sub(t0).Round(time.Hour))
	}
}

// goneOrderEnglish: TMDB in English for the texts' keeper.
type goneOrderEnglish struct{ *orderedTitles }

func (e goneOrderEnglish) Title(ctx context.Context, kind string, id int) (*tmdb.Full, error) {
	full, err := e.orderedTitles.Title(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	full.Name = "Game of Thrones"
	full.Seasons = []tmdb.Season{{Number: 1, Name: "Season 1"}, {Number: 2, Name: "Season 2"}}
	return full, nil
}

// An order gone from TMDB: the default language's kept seasons aren't
// kept as another language's texts.
func TestGoneOrderTextsNotInAnotherLanguage(t *testing.T) {
	st := keeperStore(t)
	ctx := context.Background()
	st.SetLanguages(ctx, []string{"fr-CA", "en-CA"}, "fr-CA")
	one := 1
	st.PutCatalog(ctx, []store.CatalogItem{
		{ID: id(1), Kind: "series", Name: "GoT", SortName: "got", TMDB: "1399"},
		{ID: id(2), Kind: "episode", Name: "E", SortName: "e", SeriesID: id(1), SeasonNumber: &one, EpisodeNumber: &one},
	}, 1)
	st.RefreshTitleKeys(ctx)
	src := &orderedTitles{}
	k := NewTitles(func() TitleSource { return src }, st, quiet(), time.Hour, 0)
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if err := k.ChooseOrder(ctx, 1399, "abc"); err != nil {
		t.Fatal(err)
	}
	src.gone = true
	x := NewTexts(func(string) TitleSource { return goneOrderEnglish{src} }, st, quiet(), 0, time.Hour)
	if err := x.fetch(ctx, want{"en-CA", "series", "1399"}); err != nil {
		t.Fatal(err)
	}
	infos, err := st.TitleInfos(ctx, []string{"series/tmdb/1399/s1"}, "2030-01-01", "en-CA")
	if err != nil {
		t.Fatal(err)
	}
	if s := infos["series/tmdb/1399/s1"]; !s.Untranslated && s.Name == "Saison 1" {
		t.Errorf("en-CA season 1 is the default language's text, kept as English: %q (Untranslated=%v)", s.Name, s.Untranslated)
	}
}
