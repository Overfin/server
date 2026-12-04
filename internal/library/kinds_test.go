package library

import "testing"

// A library's kind as the menu shows it: films are movies, series are
// shows; one not known yet, mixed. A library by its ID here (32 hex
// digits) and its name, plain.
func TestLibraryKinds(t *testing.T) {
	for kind, want := range map[string]string{"films": "movies", "series": "shows", "": "mixed", "movies": "mixed"} {
		lib, ok := LibraryOf(libID, "Films", kind)
		if !ok || lib.Kind != want {
			t.Errorf("%q: %+v %v, want %s", kind, lib, ok, want)
		}
	}
	lib, ok := LibraryOf(libID, "Films <b>4K</b>", "films")
	if !ok || lib.ID != LibraryPrefix+libID || lib.Name != "Films 4K" {
		t.Errorf("a library: %+v", lib)
	}
	for _, id := range []string{"", "../x", libID + "0", "zz" + libID[2:]} {
		if _, ok := LibraryOf(id, "Films", "films"); ok {
			t.Errorf("%q taken", id)
		}
	}
}
