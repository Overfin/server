package index

import (
	"context"
	"os"
	"testing"
)

// A departed film is a new file's match hint, and gives it its item, only
// when the new file's name agrees with one of the departed film's names.

// A film upgraded while a new film arrives in its folder, one pass.
func TestUpgradeBesideNewFilm(t *testing.T) {
	ctx := context.Background()
	stolen, lost, tmdbWrong := 0, 0, 0
	for i := 0; i < 10; i++ {
		b, st := setup(t)
		b.Changed(ctx, change(file("Collection/Heat (1995) 720p.mkv")))
		rows, _ := st.IndexFiles(ctx, "", "")
		h := rows[root+"/Collection/Heat (1995) 720p.mkv"].ItemID
		b.Changed(ctx, change(file("Collection/Heat (1995) 1080p.mkv"), file("Collection/Alpha (1990).mkv")))
		rows, _ = st.IndexFiles(ctx, "", "")
		nh, na := rows[root+"/Collection/Heat (1995) 1080p.mkv"].ItemID, rows[root+"/Collection/Alpha (1990).mkv"].ItemID
		if na == h {
			stolen++
		}
		if nh != h {
			lost++
		}
		if got := items(t, st); got[na].TMDB == "949" {
			tmdbWrong++
		}
	}
	if stolen+lost+tmdbWrong > 0 {
		t.Errorf("of 10: Alpha took Heat's item %d, Heat lost its item %d, Alpha taken for Heat (949) %d", stolen, lost, tmdbWrong)
	}
}

// In a collection, one film upgraded and the other deleted, one pass.
func TestUpgradeBesideDeletion(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Collection/Heat (1995) 720p.mkv"), file("Collection/Up (2009) 720p.mkv")))
	rows, _ := st.IndexFiles(ctx, "", "")
	h := rows[root+"/Collection/Heat (1995) 720p.mkv"].ItemID
	b.Changed(ctx, change(file("Collection/Heat (1995) 1080p.mkv")))
	rows, _ = st.IndexFiles(ctx, "", "")
	if nh := rows[root+"/Collection/Heat (1995) 1080p.mkv"].ItemID; nh != h {
		t.Errorf("Heat upgraded beside Up deleted: item %.8s -> %.8s", h, nh)
	}
}

// A film moved out of a collection folder (same bytes, own folder) while
// the other film of the collection is upgraded, in one pass.
func TestMovedOutBesideUpgrade(t *testing.T) {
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
		fingerprinted(t, st, dir, u, ui, rows[u.Path()].SourceID)
		os.Remove(h.Path())
		os.Remove(u.Path())
		u2 := realFile(t, dir, "Up (2009)/Up (2009) 720p.mkv", "up")
		h2 := realFile(t, dir, "Collection/Heat (1995) 1080p.mkv", "heat new")
		b.Changed(ctx, changeIn(dir, []string{"Collection", "Up (2009)"}, h2, u2))
		rows, _ = st.IndexFiles(ctx, "", "")
		if rows[u2.Path()].ItemID != ui {
			t.Errorf("moved film lost its item")
		}
		if rows[h2.Path()].ItemID != hi {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("Heat upgraded lost its item %d/10 times", lost)
	}
}
