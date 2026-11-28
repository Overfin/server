package api

import "testing"

// Titles are joined in order; an empty one adds nothing.
func TestMergeSharedNames(t *testing.T) {
	rows := []episodeJSON{{Overview: "a"}, {Overview: "b"}}
	rows[0].ID, rows[0].Name = titleID("series/tmdb/1/s1/e1"), "Rollercoaster"
	rows[1].ID, rows[1].Name = titleID("series/tmdb/1/s1/e2"), "Lawn Gnome"
	got := mergeShared(rows, []string{"series/tmdb/1/s1/e1", "series/tmdb/1/s1/e2"}, map[string]string{"series/tmdb/1/s1/e2": "series/tmdb/1/s1/e1"}, titleID)
	if len(got) != 1 || got[0].Name != "Rollercoaster / Lawn Gnome" || got[0].EpisodeEnd != 2 || got[0].Parts[1].Overview != "b" {
		t.Errorf("merged: %+v", got)
	}
}

// Rows shown by their episodes' IDs, asked by numbers: merged all the same.
func TestMergeSharedByID(t *testing.T) {
	rows := []episodeJSON{{}, {}, {}}
	rows[0].ID, rows[0].Name = titleID("series/tmdb/1/e101"), "Scylla"
	rows[1].ID, rows[1].Name = titleID("series/tmdb/1/e102"), "Breaking & Entering"
	rows[2].ID, rows[2].Name = titleID("series/tmdb/1/e103"), "Shut Down"
	ids := map[string]string{"series/tmdb/1/s4/e1": "series/tmdb/1/e101", "series/tmdb/1/s4/e2": "series/tmdb/1/e102", "series/tmdb/1/s4/e3": "series/tmdb/1/e103"}
	got := mergeShared(rows, []string{"series/tmdb/1/s4/e1", "series/tmdb/1/s4/e2", "series/tmdb/1/s4/e3"},
		map[string]string{"series/tmdb/1/s4/e2": "series/tmdb/1/s4/e1"}, func(k string) string { return titleID(ids[k]) })
	if len(got) != 2 || got[0].Name != "Scylla / Breaking & Entering" || got[0].EpisodeEnd != 2 || got[1].Name != "Shut Down" {
		t.Errorf("merged: %+v", got)
	}
}

// A file's real length is all its episodes': kept as it is when merged;
// TMDB's runtimes add up.
func TestMergeSharedLength(t *testing.T) {
	keys := []string{"series/tmdb/1/s1/e1", "series/tmdb/1/s1/e2"}
	shared := map[string]string{"series/tmdb/1/s1/e2": "series/tmdb/1/s1/e1"}
	rows := func(fromFile bool) []episodeJSON {
		r := []episodeJSON{{}, {}}
		r[0].ID, r[1].ID = titleID(keys[0]), titleID(keys[1])
		if fromFile {
			r[0].DurationMs, r[1].DurationMs, r[0].FromFile, r[1].FromFile = 5_185_597, 5_185_597, true, true
		} else {
			r[0].DurationMs, r[1].DurationMs = 2_700_000, 2_700_000
		}
		return r
	}
	if got := mergeShared(rows(true), keys, shared, titleID); got[0].DurationMs != 5_185_597 {
		t.Errorf("from the file: %d", got[0].DurationMs)
	}
	if got := mergeShared(rows(false), keys, shared, titleID); got[0].DurationMs != 5_400_000 {
		t.Errorf("TMDB's: %d", got[0].DurationMs)
	}
}
