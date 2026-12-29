package mail

import (
	"strings"
	"testing"
)

func TestCleanAddress(t *testing.T) {
	for in, ok := range map[string]bool{
		"ann@example.org":           true,
		"  ann@example.org ":        true,
		"Ann <ann@example.org>":     false,
		"ann@localhost":             false,
		"ann@intranet":              false,
		"a@[127.0.0.1]":             false,
		"ann":                       false,
		"a@b.c, d@e.f":              false,
		"ann@example.org\r\nBcc: x": false,
		"Ann@Example.ORG":           true,
	} {
		if _, got := CleanAddress(in); got != ok {
			t.Errorf("%q: %v", in, got)
		}
	}
	if out, _ := CleanAddress(" Élise@Example.ORG "); out != "élise@example.org" {
		t.Errorf("not in lower case: %q", out)
	}
}

// An address accepted is one plain address, nothing an email header could
// be split with.
func FuzzCleanAddress(f *testing.F) {
	for _, s := range []string{"ann@example.org", " ann@example.org ", "Ann <ann@example.org>", "\"a\\\"b\"@example.org", "a@b", "a@b.c\r\nBcc: x@y.z"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out, ok := CleanAddress(s)
		if !ok {
			return
		}
		if strings.ContainsAny(out, "\r\n\x00<>,;") || strings.Count(out, "@") < 1 || len(out) > 254 {
			t.Fatalf("%q -> %q", s, out)
		}
	})
}
