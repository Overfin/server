package index

import (
	"context"
	"testing"
)

// Episodes a series' files name but don't number (Specials named only,
// a season's named files): one item each, not all of them one item.
func TestNumberlessEpisodesApart(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	fs := []string{"Plain Show/Season 1/Plain Show - S01E01.mkv", "Plain Show/Specials/Plain Show - Behind the scenes.mkv",
		"Plain Show/Specials/Plain Show - Bloopers.mkv"}
	c := change()
	for _, r := range fs {
		c = change(append(c.Files, file(r))...)
	}
	b.Changed(ctx, c)
	rows, err := st.IndexFiles(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	behind, bloopers := rows[root+"/"+fs[1]].ItemID, rows[root+"/"+fs[2]].ItemID
	if behind == "" || behind == bloopers {
		t.Fatalf("two named specials in one item %q", behind)
	}
	got := items(t, st)
	if got[behind].Kind != "episode" || got[bloopers].Kind != "episode" || got[behind].SeriesID != got[rows[root+"/"+fs[0]].ItemID].SeriesID {
		t.Errorf("specials: %+v %+v", got[behind], got[bloopers])
	}
}

// One numberless special in two versions stays one item.
func TestNumberlessVersionsTogether(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	fs := []string{"Plain Show/Season 1/Plain Show - S01E01.mkv", "Plain Show/Specials/Plain Show - Bloopers 720p.mkv",
		"Plain Show/Specials/Plain Show - Bloopers 1080p.mkv"}
	c := change()
	for _, r := range fs {
		c = change(append(c.Files, file(r))...)
	}
	b.Changed(ctx, c)
	rows, err := st.IndexFiles(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if a, b := rows[root+"/"+fs[1]], rows[root+"/"+fs[2]]; a.ItemID != b.ItemID || a.SourceID == b.SourceID {
		t.Errorf("720p %.8s/%.8s, 1080p %.8s/%.8s: want one item, two versions", a.ItemID, a.SourceID, b.ItemID, b.SourceID)
	}
}
