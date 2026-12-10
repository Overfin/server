package textclean

import "testing"

// Characters that show nothing passed Plain and Name: "ad​min" was
// accepted and looked like "admin".
func TestInvisibleCharacters(t *testing.T) {
	for _, r := range []rune{0x200B, 0xFEFF, 0x2060, 0x00AD, 0xE0041, 0x180E} {
		in := "ad" + string(r) + "min"
		if out := Plain(in, 100); out != "admin" {
			t.Errorf("Plain kept U+%04X: %q", r, out)
		}
		if name, ok := Name(in, 64); ok {
			t.Errorf("Name accepted U+%04X: %q", r, name)
		}
	}
	// What needs them keeps them: a Persian word's non-joiner, a family
	// emoji's joiners, England's flag.
	for _, s := range []string{"می\u200cخواهم", "\U0001F468\u200d\U0001F469\u200d\U0001F467", "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"} {
		if out := Plain(s, 100); out != s {
			t.Errorf("Plain(%q) = %q", s, out)
		}
	}
}
