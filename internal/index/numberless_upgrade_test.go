package index

import (
	"context"
	"testing"
)

// A numberless special upgraded (720p replaced by 1080p) keeps its item:
// matched by its name, as it has no number to be placed by.
func TestNumberlessUpgradeKeepsItem(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Plain Show/Season 1/Plain Show - S01E01.mkv"), file("Plain Show/Specials/Plain Show - Bloopers 720p.mkv"),
		file("Plain Show/Specials/Plain Show - Behind the scenes.mkv")))
	rows, _ := st.IndexFiles(ctx, "", "")
	was := rows[root+"/Plain Show/Specials/Plain Show - Bloopers 720p.mkv"].ItemID
	other := rows[root+"/Plain Show/Specials/Plain Show - Behind the scenes.mkv"].ItemID
	b.Changed(ctx, change(file("Plain Show/Season 1/Plain Show - S01E01.mkv"), file("Plain Show/Specials/Plain Show - Bloopers 1080p.mkv"),
		file("Plain Show/Specials/Plain Show - Behind the scenes.mkv")))
	rows, _ = st.IndexFiles(ctx, "", "")
	if now := rows[root+"/Plain Show/Specials/Plain Show - Bloopers 1080p.mkv"].ItemID; now != was {
		t.Errorf("numberless special upgraded: item %.8s -> %.8s", was, now)
	}
	if rows[root+"/Plain Show/Specials/Plain Show - Behind the scenes.mkv"].ItemID != other {
		t.Error("the other special's item changed")
	}
}

// Two departed specials whose names both begin with the new one's: which
// it is can't be told, so it takes neither's item.
func TestNumberlessUpgradeAmbiguous(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	b.Changed(ctx, change(file("Plain Show/Season 1/Plain Show - S01E01.mkv"), file("Plain Show/Specials/Plain Show - Bloopers Extended.mkv"),
		file("Plain Show/Specials/Plain Show - Bloopers Uncut.mkv")))
	rows, _ := st.IndexFiles(ctx, "", "")
	a, c := rows[root+"/Plain Show/Specials/Plain Show - Bloopers Extended.mkv"].ItemID, rows[root+"/Plain Show/Specials/Plain Show - Bloopers Uncut.mkv"].ItemID
	if a == c {
		t.Fatal("two specials in one item")
	}
	b.Changed(ctx, change(file("Plain Show/Season 1/Plain Show - S01E01.mkv"), file("Plain Show/Specials/Plain Show - Bloopers 1080p.mkv")))
	rows, _ = st.IndexFiles(ctx, "", "")
	if now := rows[root+"/Plain Show/Specials/Plain Show - Bloopers 1080p.mkv"].ItemID; now == a || now == c {
		t.Errorf("took a departed special's item (%.8s) without knowing which", now)
	}
}
