package library

import (
	"strings"
	"testing"
)

const libID = "0123456789abcdef0123456789abcdef"

func TestUnwrap(t *testing.T) {
	if id, ok := Unwrap(LibraryPrefix, LibraryPrefix+libID); !ok || id != libID {
		t.Error("valid ID refused")
	}
	for _, bad := range []string{"", libID, "item_" + libID, LibraryPrefix + "../../x", LibraryPrefix + strings.ToUpper(libID)} {
		if _, ok := Unwrap(LibraryPrefix, bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
