package library

import (
	"strings"
	"testing"
)

const jfID = "0123456789abcdef0123456789abcdef"

func TestUnwrap(t *testing.T) {
	if id, ok := Unwrap(ItemPrefix, ItemPrefix+jfID); !ok || id != jfID {
		t.Error("valid ID refused")
	}
	for _, bad := range []string{"", jfID, "lib_" + jfID, ItemPrefix + "../../x", ItemPrefix + strings.ToUpper(jfID)} {
		if _, ok := Unwrap(ItemPrefix, bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
