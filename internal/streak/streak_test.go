package streak

import "testing"

// First failures are suspected and stop the pass at Limit in a row; one
// that went through ends the run; a suspect's failure is to be recorded,
// outside the run.
func TestPass(t *testing.T) {
	var s Suspects
	p := Pass{Suspects: &s}
	if rec, stop := p.Failed("a"); rec || stop {
		t.Error("a's first")
	}
	p.Went("b")
	for i, k := range []string{"c", "d", "e"} {
		if rec, stop := p.Failed(k); rec || stop != (i == 2) {
			t.Errorf("%s: %v %v", k, rec, stop)
		}
	}
	p = Pass{Suspects: &s}
	if rec, stop := p.Failed("a"); !rec || stop {
		t.Error("a's second")
	}
	if s.Has("a") || !s.Has("c") {
		t.Error("suspects")
	}
	p.Went("c")
	if s.Has("c") {
		t.Error("c went through")
	}
}
