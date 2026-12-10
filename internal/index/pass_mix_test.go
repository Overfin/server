package index

import (
	"context"
	"errors"
	"os"
	"testing"

	rtmdb "github.com/C0PT3R/reelid/tmdb"
)

// a film moved out of a collection folder (same bytes, own folder) while
// the other film of the collection is upgraded, in one pass.
func TestMovedOutBesideAnUpgrade(t *testing.T) {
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

type seasonFailing struct{ *fakeTMDB }

func (s seasonFailing) Season(context.Context, int, int) ([]rtmdb.Episode, error) {
	return nil, errors.New("tmdb: 503")
}

// TMDB failing a season while a series is placed: the series waits for
// another try, and the rest of the change (another title) is indexed.
func TestSeasonFailureWaitsAlone(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Source = seasonFailing{&fakeTMDB{}}
	b.Changed(ctx, change(file("Heat (1995)/Heat (1995) Bluray-1080p.mkv"), file("Dark (2017)/Season 1/Dark - S01E01 - Secrets.mkv")))
	if heat, _ := st.IndexFiles(ctx, "lib", "Heat (1995)"); len(heat) != 1 {
		t.Errorf("a season's TMDB failure left the whole change unindexed (Heat: %d files)", len(heat))
	}
	if again := b.Again("lib"); len(again) != 1 || again[0] != "Dark (2017)" {
		t.Errorf("left for another try: %v, want the series", again)
	}
}
