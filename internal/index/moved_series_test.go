package index

import (
	"context"
	"os"
	"testing"
)

// An episode misfiled in another series' folder, moved to its own: each
// series keeps its ID, whichever sorts first (the moved file's old item
// belongs to the other series).
func TestEpisodeMovedBetweenSeriesKeepsIDs(t *testing.T) {
	ctx := context.Background()
	for i := 0; i < 40; i++ {
		b, st := setup(t)
		dir := t.TempDir()
		a1 := realFile(t, dir, "Alpha Show/Season 1/Alpha Show - S01E01.mkv", "alpha 1")
		m := realFile(t, dir, "Beta Show/Season 1/Alpha Show - S01E02.mkv", "alpha 2 misfiled")
		b1 := realFile(t, dir, "Beta Show/Season 1/Beta Show - S01E01.mkv", "beta 1")
		b.Changed(ctx, changeIn(dir, []string{"Alpha Show", "Beta Show"}, a1, m, b1))
		rows, _ := st.IndexFiles(ctx, "", "")
		got := items(t, st)
		alpha, beta := got[rows[a1.Path()].ItemID].SeriesID, got[rows[b1.Path()].ItemID].SeriesID
		if beta > alpha {
			continue // the case needs Beta's series ID below Alpha's
		}
		fingerprinted(t, st, dir, m, rows[m.Path()].ItemID, rows[m.Path()].SourceID)
		os.Remove(m.Path())
		moved := realFile(t, dir, "Alpha Show/Season 1/Alpha Show - S01E02.mkv", "alpha 2 misfiled")
		b.Changed(ctx, changeIn(dir, []string{"Alpha Show", "Beta Show"}, a1, moved, b1))
		rows, _ = st.IndexFiles(ctx, "", "")
		got = items(t, st)
		nalpha, nbeta := got[rows[a1.Path()].ItemID].SeriesID, got[rows[b1.Path()].ItemID].SeriesID
		if nalpha != alpha || nbeta != beta {
			t.Errorf("alpha %.8s -> %.8s; beta %.8s -> %.8s: a series' ID changed", alpha, nalpha, beta, nbeta)
		}
		if got[rows[moved.Path()].ItemID].SeriesID != alpha {
			t.Errorf("the moved episode isn't in Alpha")
		}
		return
	}
	t.Skip("Beta's ID never sorted below Alpha's")
}
