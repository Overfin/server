package store

import (
	"context"
	"testing"
	"time"
)

// An admin's edit of the same field under both IDs of a merge: the later
// one is kept, whichever ID it was under.
func TestMoveGoneKeepsTheLaterEdit(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	early, late := time.Unix(1_700_000_000, 0), time.Unix(1_700_100_000, 0)
	for _, e := range []struct {
		tmdb, field, value string
		at                 time.Time
	}{
		{"100", "name", "The old ID's, later", late},
		{"200", "name", "The new ID's, earlier", early},
		{"100", "overview", "The old ID's, earlier", early},
		{"200", "overview", "The new ID's, later", late},
	} {
		if err := s.SetTitleEdit(ctx, "movie", e.tmdb, e.field, "fr", e.value, e.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MoveGone(ctx, "movie", "100", "200", late); err != nil {
		t.Fatal(err)
	}
	edits, err := s.TitleEdits(ctx, "movie", "200")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range edits {
		got[e.Field] = e.Value
	}
	if got["name"] != "The old ID's, later" || got["overview"] != "The new ID's, later" || len(got) != 2 {
		t.Errorf("kept: %v", got)
	}
	if old, _ := s.TitleEdits(ctx, "movie", "100"); len(old) != 0 {
		t.Errorf("left under the old ID: %+v", old)
	}
}
