package index

import (
	"context"
	"testing"
)

// A folder with two films, both files replaced in one pass: neither takes
// the other's item, and the second doesn't take the first one's title.
func TestCollectionBothReplaced(t *testing.T) {
	ctx := context.Background()
	for range 6 { // item IDs are random: the swap needed the wrong order
		b, st := setup(t)
		b.Changed(ctx, change(file("Collection/Heat (1995) 720p.mkv"), file("Collection/Up (2009) 720p.mkv")))
		rows, _ := st.IndexFiles(ctx, "", "")
		h, u := rows[root+"/Collection/Heat (1995) 720p.mkv"].ItemID, rows[root+"/Collection/Up (2009) 720p.mkv"].ItemID
		b.Changed(ctx, change(file("Collection/Heat (1995) 1080p.mkv"), file("Collection/Up (2009) 1080p.mkv")))
		rows, _ = st.IndexFiles(ctx, "", "")
		nh, nu := rows[root+"/Collection/Heat (1995) 1080p.mkv"].ItemID, rows[root+"/Collection/Up (2009) 1080p.mkv"].ItemID
		if nh == u || nu == h {
			t.Fatalf("films' items swapped: Heat %.8s -> %.8s, Up %.8s -> %.8s", h, nh, u, nu)
		}
		got := items(t, st)
		if got[nu].TMDB == got[nh].TMDB && got[nu].TMDB != "" {
			t.Fatalf("Up took Heat's title %s (Heat %.8s, Up %.8s, before %.8s %.8s)", got[nh].TMDB, nh, nu, h, u)
		}
	}
}

// One film's file replaced, in a folder whose other film stays: it keeps
// its item.
func TestCollectionOneReplacedKeepsItem(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Collection/Heat (1995) 720p.mkv"), file("Collection/Up (2009) 720p.mkv")))
	rows, _ := st.IndexFiles(ctx, "", "")
	h := rows[root+"/Collection/Heat (1995) 720p.mkv"].ItemID
	b.Changed(ctx, change(file("Collection/Heat (1995) 1080p.mkv"), file("Collection/Up (2009) 720p.mkv")))
	rows, _ = st.IndexFiles(ctx, "", "")
	if nh := rows[root+"/Collection/Heat (1995) 1080p.mkv"].ItemID; nh != h {
		t.Errorf("Heat %.8s -> %.8s", h, nh)
	}
}
