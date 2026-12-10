package index

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A version removed from a film's folder, found again in another folder
// by a later change, joins the film's item; the first folder emptied, the
// item stays, held by the other folder's file.
func TestItemHeldByAnotherFolder(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	v1 := realFile(t, dir, "Heat (1995)/Heat (1995) Bluray-1080p.mkv", "heat 1080")
	v2 := realFile(t, dir, "Heat (1995)/Heat (1995) Bluray-2160p.mkv", "heat 2160")
	b.Changed(ctx, changeIn(dir, []string{"Heat (1995)"}, v1, v2))
	rows, _ := st.IndexFiles(ctx, "", "")
	fingerprinted(t, st, dir, v2, rows[v2.Path()].ItemID, rows[v2.Path()].SourceID)
	os.Remove(v2.Path())
	b.Changed(ctx, changeIn(dir, []string{"Heat (1995)"}, v1))
	m := realFile(t, dir, "Heat 1995/Heat (1995) Bluray-2160p.mkv", "heat 2160")
	b.Changed(ctx, changeIn(dir, []string{"Heat 1995"}, v1, m))
	os.RemoveAll(filepath.Join(dir, "Heat (1995)"))
	b.Changed(ctx, changeIn(dir, []string{"Heat (1995)"}, m))
	rows, _ = st.IndexFiles(ctx, "", "")
	if len(rows) != 1 {
		t.Fatalf("rows: %v", rows)
	}
	id := rows[m.Path()].ItemID
	if got, _ := st.IndexedItems(ctx, []string{id}); len(got) == 0 {
		t.Errorf("the file in Heat 1995 points to item %.8s, no longer in the catalog", id)
	}
	// That folder emptied too, the item goes.
	os.RemoveAll(filepath.Join(dir, "Heat 1995"))
	b.Changed(ctx, changeIn(dir, []string{"Heat 1995"}))
	if got, _ := st.IndexedItems(ctx, []string{id}); len(got) != 0 {
		t.Errorf("the item with no file left: %v", got)
	}
}
