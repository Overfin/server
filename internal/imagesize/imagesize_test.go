package imagesize

import "testing"

// Widths asked are served as the next one made, the largest beyond; size
// names stand for fixed ones.
func TestWidths(t *testing.T) {
	for _, tc := range []struct {
		typ         string
		asked, want int
		ok          bool
	}{
		{"poster", 1, 210, true}, {"poster", 210, 210, true}, {"poster", 211, 280, true}, {"poster", 5000, 800, true},
		{"backdrop", 700, 1280, true}, {"still", 4000, 1280, true}, {"poster", 0, 0, false}, {"trailer", 100, 0, false},
	} {
		if got, ok := Width(tc.typ, tc.asked); got != tc.want || ok != tc.ok {
			t.Errorf("%s %d: %d %v", tc.typ, tc.asked, got, ok)
		}
	}
	for typ, sizes := range named {
		for _, w := range sizes {
			if got, _ := Width(typ, w); got != w {
				t.Errorf("%s: %d isn't served", typ, w)
			}
		}
	}
	if Smallest("backdrop") != 320 || Smallest("nothing") != 0 {
		t.Error("smallest")
	}
}
