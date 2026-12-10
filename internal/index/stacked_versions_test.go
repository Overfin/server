package index

import (
	"context"
	"testing"
)

// A film in two parts, in two versions: each version's second part joins
// its own first part, not whichever version came last.
func TestStackedFilmTwoVersions(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	fs := []string{"Heat (1995)/Heat (1995) 720p cd1.mkv", "Heat (1995)/Heat (1995) 720p cd2.mkv",
		"Heat (1995)/Heat (1995) 1080p cd1.mkv", "Heat (1995)/Heat (1995) 1080p cd2.mkv"}
	c := change()
	for _, r := range fs {
		c = change(append(c.Files, file(r))...)
	}
	b.Changed(ctx, c)
	rows, err := st.IndexFiles(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	src := func(r string) string { return rows[root+"/"+r].SourceID }
	if src(fs[0]) == "" || src(fs[0]) != src(fs[1]) {
		t.Errorf("720p: cd1 %q, cd2 %q: want one version", src(fs[0]), src(fs[1]))
	}
	if src(fs[2]) == "" || src(fs[2]) != src(fs[3]) {
		t.Errorf("1080p: cd1 %q, cd2 %q: want one version", src(fs[2]), src(fs[3]))
	}
	if src(fs[0]) == src(fs[2]) {
		t.Errorf("720p and 1080p share version %q", src(fs[0]))
	}
}
