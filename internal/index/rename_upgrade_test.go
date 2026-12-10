package index

import (
	"context"
	"os"
	"testing"
)

// One film of a collection folder renamed (same file, found again by
// fingerprint), the other upgraded, in one pass: the renamed one's item
// isn't taken for a second departed film, so the upgraded one keeps its own.
func TestRenameBesideAnUpgrade(t *testing.T) {
	ctx := context.Background()
	lost := 0
	for i := 0; i < 10; i++ {
		b, st := setup(t)
		dir := t.TempDir()
		h := realFile(t, dir, "Collection/Heat (1995) 720p.mkv", "heat")
		u := realFile(t, dir, "Collection/Up (2009) 720p.mkv", "up")
		b.Changed(ctx, changeIn(dir, []string{"Collection"}, h, u))
		rows, _ := st.IndexFiles(ctx, "", "")
		hi, ui := rows[h.Path()].ItemID, rows[u.Path()].ItemID
		fingerprinted(t, st, dir, h, hi, rows[h.Path()].SourceID)
		os.Remove(h.Path())
		os.Remove(u.Path())
		h2 := realFile(t, dir, "Collection/Heat (1995).mkv", "heat")
		u2 := realFile(t, dir, "Collection/Up (2009) 1080p.mkv", "up new")
		b.Changed(ctx, changeIn(dir, []string{"Collection"}, h2, u2))
		rows, _ = st.IndexFiles(ctx, "", "")
		if rows[h2.Path()].ItemID != hi {
			t.Errorf("the renamed film lost its item")
		}
		if rows[u2.Path()].ItemID != ui {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("Up upgraded lost its item %d/10 times", lost)
	}
}
