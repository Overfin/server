package library

import (
	"strings"
	"testing"
)

const libID = "0123456789abcdef0123456789abcdef"

func TestUnwrap(t *testing.T) {
	if id, ok := Unwrap(ItemPrefix, ItemPrefix+libID); !ok || id != libID {
		t.Error("valid ID refused")
	}
	for _, bad := range []string{"", libID, "lib_" + libID, ItemPrefix + "../../x", ItemPrefix + strings.ToUpper(libID)} {
		if _, ok := Unwrap(ItemPrefix, bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
