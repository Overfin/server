package textclean

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPlain(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Walt and Hank<br/>face off.", "Walt and Hank face off."},
		{"<script>alert(1)</script>Title", "alert(1) Title"},
		{"<i>Italic</i> &amp; bold", "Italic & bold"},
		{"&lt;script&gt;alert(1)", "alert(1)"}, // decoded markup is stripped too
		{"a < b and <3", "a < b and <3"},       // a lone < is just text
		{"<!-- hidden -->shown", "shown"},
		{"Tom <Special edition", "Tom Special edition"}, // a tag never closed: the text stays
		{"<<a and", "< a and"},
		{"Para one.\n\nPara two.", "Para one.\n\nPara two."},
		{"lots   of \t spaces", "lots of spaces"},
		{"evil\u202Egnp.exe", "evilgnp.exe"},
		{"bell\x07char", "bell char"},
		{"  trimmed  ", "trimmed"},
	}
	for _, tt := range tests {
		if got := Plain(tt.in, 1000); got != tt.want {
			t.Errorf("Plain(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestPlainLength(t *testing.T) {
	got := Plain(strings.Repeat("é", 100), 51)
	if len(got) > 51 || !utf8.ValidString(got) {
		t.Errorf("got %d bytes, valid UTF-8: %v", len(got), utf8.ValidString(got))
	}
}

// Names are tidied and counted in characters.
func TestName(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"  Bob   Smith ", "Bob Smith", true},
		{strings.Repeat("é", 10), strings.Repeat("é", 10), true},
		{strings.Repeat("é", 11), strings.Repeat("é", 11), false},
		{"<b>x</b>", "<b>x</b>", false},
		{"", "", true},
	} {
		if got, ok := Name(tc.in, 10); got != tc.want || ok != tc.ok {
			t.Errorf("Name(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// A cut keeps characters whole: a decomposed accent with its letter, a
// joined emoji, a flag, a skin tone, England's flag.
func TestPlainCutsWholeCharacters(t *testing.T) {
	family := "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	england := "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"
	for _, tt := range []struct {
		in   string
		max  int
		want string
	}{
		{"cafe\u0301", 5, "caf"},           // e + its accent: both go
		{"cafe\u0301", 6, "cafe\u0301"},    // fits
		{"a" + family, 1 + 4 + 3 + 4, "a"}, // a family cut after its joiner: it goes whole
		{"a" + family, 1 + 4, "a"},         // before its first joiner
		{"a\U0001F1EB\U0001F1F7\U0001F1E8\U0001F1E6", 1 + 4 + 4 + 4, "a\U0001F1EB\U0001F1F7"}, // France, half of Canada
		{"a\U0001F1EB\U0001F1F7", 1 + 4, "a"},                                                 // half of France
		{"a\U0001F44D\U0001F3FD", 1 + 4, "a"},                                                 // a thumb without its tone
		{"a" + england, 1 + 4 + 8, "a"},                                                       // England's flag cut in its tags
		{"\u0928\u092E\u0938\u094D\u0924\u0947", 9 + 2, "\u0928\u092E"},                       // a letter cut from its virama goes with it
	} {
		got := Plain(tt.in, tt.max)
		if got != tt.want {
			t.Errorf("Plain(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
		}
	}
}

// A name typed decomposed is the same name, one character for each.
func TestNameNFC(t *testing.T) {
	name, ok := Name("Ame\u0301lie", 6)
	if !ok || name != "Am\u00E9lie" {
		t.Errorf("Name = %q %v", name, ok)
	}
}
