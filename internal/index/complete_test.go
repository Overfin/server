package index

import (
	"context"
	"testing"
)

// After a whole walk, a title the index has that the walk didn't find
// goes, unless it's still being written (Waiting).
func TestWholeWalkGoneTitles(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	heat := file("Heat (1995)/Heat (1995) Bluray-1080p.mkv")
	dark := file("Dark (2017)/Season 1/Dark - S01E01.mkv")
	b.Changed(ctx, change(heat, dark))
	if rows, _ := st.IndexFiles(ctx, "", ""); len(rows) != 2 {
		t.Fatalf("rows: %d", len(rows))
	}
	c := change()
	c.Complete, c.Waiting = true, []string{"Dark (2017)"}
	b.Changed(ctx, c)
	rows, _ := st.IndexFiles(ctx, "", "")
	if _, ok := rows[heat.Path()]; ok || len(rows) != 1 {
		t.Errorf("after a whole walk without Heat, Dark waiting: %v", rows)
	}
	c.Waiting = nil
	b.Changed(ctx, c)
	if rows, _ := st.IndexFiles(ctx, "", ""); len(rows) != 0 {
		t.Errorf("after a whole walk without either: %v", rows)
	}
}
