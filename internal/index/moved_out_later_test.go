package index

import (
	"context"
	"os"
	"testing"
)

// A film moved out of a collection folder whose new title can't be matched
// in that pass (TMDB out of reach) doesn't cost the film upgraded beside it
// its item: the moved one, not found again, isn't taken for it.
func TestMovedOutUnmatchedBesideUpgrade(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	h := realFile(t, dir, "Collection/Heat (1995) 720p.mkv", "heat")
	u := realFile(t, dir, "Collection/Up (2009) 720p.mkv", "up")
	b.Changed(ctx, changeIn(dir, []string{"Collection"}, h, u))
	rows, _ := st.IndexFiles(ctx, "", "")
	hi := rows[h.Path()].ItemID
	fingerprinted(t, st, dir, u, rows[u.Path()].ItemID, rows[u.Path()].SourceID)
	os.Remove(h.Path())
	os.Remove(u.Path())
	u2 := realFile(t, dir, "Up (2009)/Up (2009) 720p.mkv", "up")
	h2 := realFile(t, dir, "Collection/Heat (1995) 1080p.mkv", "heat new")
	b.Source.(*fakeTMDB).failing = "up"
	b.Changed(ctx, changeIn(dir, []string{"Collection", "Up (2009)"}, h2, u2))
	rows, _ = st.IndexFiles(ctx, "", "")
	if _, ok := rows[u2.Path()]; ok {
		t.Log("Up indexed though TMDB failed it")
	}
	if rows[h2.Path()].ItemID != hi {
		t.Errorf("Heat upgraded lost its item beside Up moved out unmatched")
	}
}

// A film moved out whose file arrives in a later change (moved across
// filesystems: deleted first, written later) doesn't cost the film
// upgraded beside it its item, and keeps its own when it arrives.
func TestMovedOutLaterBesideUpgrade(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	h := realFile(t, dir, "Collection/Heat (1995) 720p.mkv", "heat")
	u := realFile(t, dir, "Collection/Up (2009) 720p.mkv", "up")
	b.Changed(ctx, changeIn(dir, []string{"Collection"}, h, u))
	rows, _ := st.IndexFiles(ctx, "", "")
	hi, ui := rows[h.Path()].ItemID, rows[u.Path()].ItemID
	fingerprinted(t, st, dir, u, ui, rows[u.Path()].SourceID)
	os.Remove(h.Path())
	os.Remove(u.Path())
	h2 := realFile(t, dir, "Collection/Heat (1995) 1080p.mkv", "heat new")
	b.Changed(ctx, changeIn(dir, []string{"Collection"}, h2))
	rows, _ = st.IndexFiles(ctx, "", "")
	if rows[h2.Path()].ItemID != hi {
		t.Errorf("Heat upgraded lost its item while Up was on its way")
	}
	u2 := realFile(t, dir, "Up (2009)/Up (2009) 720p.mkv", "up")
	b.Changed(ctx, changeIn(dir, []string{"Up (2009)"}, u2))
	rows, _ = st.IndexFiles(ctx, "", "")
	if rows[u2.Path()].ItemID != ui {
		t.Errorf("Up, arrived later, lost its item")
	}
}
