package index

import (
	"context"
	"os"
	"testing"
	"time"
)

// An episode renamed into another season (found again by
// fingerprint) keeps its item; its old season, left with nothing, goes.
func TestEmptySeasonGoes(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	e1 := realFile(t, dir, "Alpha Show/Season 1/Alpha Show - S01E01.mkv", "alpha 1")
	b.Changed(ctx, changeIn(dir, []string{"Alpha Show"}, e1))
	rows, _ := st.IndexFiles(ctx, "", "")
	r := rows[e1.Path()]
	fingerprinted(t, st, dir, e1, r.ItemID, r.SourceID)
	series := items(t, st)[r.ItemID].SeriesID
	os.Remove(e1.Path())
	e2 := realFile(t, dir, "Alpha Show/Season 2/Alpha Show - S02E01.mkv", "alpha 1")
	b.Changed(ctx, changeIn(dir, []string{"Alpha Show"}, e2))
	rows, _ = st.IndexFiles(ctx, "", "")
	if rows[e2.Path()].ItemID != r.ItemID {
		t.Fatalf("not found again by fingerprint")
	}
	kids, _ := st.SeriesItems(ctx, series)
	for _, it := range kids {
		if it.Kind == "season" && it.Season == 1 {
			t.Errorf("season 1 kept with no episode: %s", it.ID)
		}
	}
}

// A season kept in its own title folder merged into the
// series' folder: the second series item, and its season, go.
func TestMergedSeriesGoes(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	e1 := realFile(t, dir, "Alpha Show/Season 1/Alpha Show - S01E01.mkv", "alpha 1")
	e2 := realFile(t, dir, "Alpha Show S02/Alpha Show - S02E01.mkv", "alpha 2")
	b.Changed(ctx, changeIn(dir, []string{"Alpha Show", "Alpha Show S02"}, e1, e2))
	rows, _ := st.IndexFiles(ctx, "", "")
	r2 := rows[e2.Path()]
	fingerprinted(t, st, dir, e2, r2.ItemID, r2.SourceID)
	got := items(t, st)
	s1, s2 := got[rows[e1.Path()].ItemID].SeriesID, got[r2.ItemID].SeriesID
	if s1 == s2 {
		t.Fatalf("one series already")
	}
	os.RemoveAll(dir + "/Alpha Show S02")
	m := realFile(t, dir, "Alpha Show/Season 2/Alpha Show - S02E01.mkv", "alpha 2")
	b.Changed(ctx, changeIn(dir, []string{"Alpha Show", "Alpha Show S02"}, e1, m))
	rows, _ = st.IndexFiles(ctx, "", "")
	if rows[m.Path()].ItemID != r2.ItemID {
		t.Fatalf("not found again")
	}
	left, _ := st.IndexedItems(ctx, []string{s2})
	kids, _ := st.SeriesItems(ctx, s2)
	if len(left) != 0 || len(kids) != 0 {
		t.Errorf("series %s kept: %d, its items %v", s2, len(left), kids)
	}
}

// A season folder split out to its own title folder: the
// season that left stays, empty, in the series that kept the ID.
func TestSplitSeasonGoes(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	e1 := realFile(t, dir, "Alpha Show/Season 1/Alpha Show - S01E01.mkv", "alpha 1")
	e2 := realFile(t, dir, "Alpha Show/Season 2/Alpha Show - S02E01.mkv", "alpha 2")
	b.Changed(ctx, changeIn(dir, []string{"Alpha Show"}, e1, e2))
	rows, _ := st.IndexFiles(ctx, "", "")
	r2 := rows[e2.Path()]
	fingerprinted(t, st, dir, e2, r2.ItemID, r2.SourceID)
	os.RemoveAll(dir + "/Alpha Show/Season 2")
	m := realFile(t, dir, "Alpha Show S02/Alpha Show - S02E01.mkv", "alpha 2")
	b.Changed(ctx, changeIn(dir, []string{"Alpha Show", "Alpha Show S02"}, e1, m))
	rows, _ = st.IndexFiles(ctx, "", "")
	got := items(t, st)
	for _, p := range []string{e1.Path(), m.Path()} {
		it := got[rows[p].ItemID]
		kids, _ := st.SeriesItems(ctx, it.SeriesID)
		for _, k := range kids {
			if k.Kind != "season" {
				continue
			}
			has := false
			for _, e := range kids {
				if e.Kind == "episode" && e.SeasonID == k.ID {
					has = true
				}
			}
			if !has {
				t.Errorf("series %.8s: season %d has no episode", it.SeriesID, k.Season)
			}
		}
	}
}

// A season folder merged into its series' folder: the season that goes
// is still here, in the other series item; it didn't leave.
func TestMergedSeasonDidntLeave(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	e1 := realFile(t, dir, "Dark (2017)/Season 1/Dark - S01E01.mkv", "dark 1")
	e2 := realFile(t, dir, "Dark S01 rest/Dark - S01E02.mkv", "dark 2")
	b.Changed(ctx, changeIn(dir, []string{"Dark (2017)", "Dark S01 rest"}, e1, e2))
	rows, _ := st.IndexFiles(ctx, "", "")
	r2 := rows[e2.Path()]
	fingerprinted(t, st, dir, e2, r2.ItemID, r2.SourceID)
	got := items(t, st)
	s1, s2 := got[rows[e1.Path()].ItemID].SeriesID, got[r2.ItemID].SeriesID
	if series, _ := st.IndexedItems(ctx, []string{s1, s2}); s1 == s2 || series[s1].TMDB != "70523" || series[s2].TMDB != "70523" {
		t.Fatalf("two series items of Dark expected: %+v", series)
	}
	os.RemoveAll(dir + "/Dark S01 rest")
	m := realFile(t, dir, "Dark (2017)/Season 1/Dark - S01E02.mkv", "dark 2")
	b.Changed(ctx, changeIn(dir, []string{"Dark (2017)", "Dark S01 rest"}, e1, m))
	if left := items(t, st)[r2.ItemID]; left.SeriesID == got[r2.ItemID].SeriesID {
		t.Fatalf("the episode is still in the series item it left")
	}
	if events, _ := st.TitleHistory(ctx, time.Time{}, "left", 0, 10); len(events) != 0 {
		t.Errorf("left: %+v", events)
	}
}
