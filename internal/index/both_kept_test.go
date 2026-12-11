package index

import (
	"context"
	"testing"
)

// "E01E02" beside "E01": two episodes, the range kept; not one item with
// the double episode as a version of E01.
func TestDoubleEpisodeBesideItsFirst(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	fs := []string{"Plain Show/Season 1/Plain Show - S01E01.mkv", "Plain Show/Season 1/Plain Show - S01E01E02.mkv"}
	b.Changed(ctx, change(file(fs[0]), file(fs[1])))
	rows, err := st.IndexFiles(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	one, double := rows[root+"/"+fs[0]].ItemID, rows[root+"/"+fs[1]].ItemID
	if one == "" || one == double {
		t.Fatalf("E01 %q, E01E02 %q: want two items", one, double)
	}
	got := items(t, st)
	if e := got[double]; e.Kind != "episode" || e.Episode != 1 {
		t.Errorf("the double episode: %+v", e)
	}
}

// Two folders of one library holding the same path: both files kept,
// each subtitle with its own folder's video.
func TestSamePathInTwoFolders(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	const other = "/media/other"
	rel := "Plain Film (2001)/Plain Film (2001).mkv"
	a := file(rel)
	o := file(rel)
	o.Root = other
	sub := file("Plain Film (2001)/Plain Film (2001).en.srt")
	sub.Root = other
	c := change(a, o, sub)
	c.Library.Folders = []string{root, other}
	b.Changed(ctx, c)
	rows, err := st.IndexFiles(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	ra, ro := rows[root+"/"+rel], rows[other+"/"+rel]
	if ra.ItemID == "" || ro.ItemID == "" {
		t.Fatalf("kept: %q %q", ra.ItemID, ro.ItemID)
	}
	if len(ra.Subtitles) != 0 || len(ro.Subtitles) != 1 || ro.Subtitles[0].Path != other+"/Plain Film (2001)/Plain Film (2001).en.srt" {
		t.Errorf("subtitles: %+v / %+v", ra.Subtitles, ro.Subtitles)
	}
}
