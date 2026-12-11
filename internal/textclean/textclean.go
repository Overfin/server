// Package textclean turns untrusted metadata into plain text (SECURITY.md
// rule 15). Metadata comes from internet providers and media files, so it may
// carry markup, control characters or invisible direction overrides. What
// comes out is plain text, safe to show anywhere, and never longer than asked.
package textclean

import (
	"html"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Name tidies a name someone typed (a profile's, a category's…): spaces
// around it go, and runs of them inside become one. ok is false unless
// it's then plain text of at most max characters, accented ones and other
// scripts counted as one each; "" is ok.
func Name(s string, max int) (name string, ok bool) {
	// One form (NFC): a decomposed "é" is one character, and the same
	// name typed either way is the same name.
	name = norm.NFC.String(strings.Join(strings.Fields(s), " "))
	return name, utf8.RuneCountInString(name) <= max && Plain(name, len(name)) == name
}

// Plain removes markup, control characters and bidirectional overrides,
// collapses runs of whitespace (keeping paragraph breaks), and cuts the
// result to at most max bytes without splitting a character: an accent's
// combining mark, a joined emoji or a flag stays whole or goes whole.
func Plain(s string, max int) string {
	// Invisible characters go before tags are looked for: dropped later,
	// "<\u202Escript>" would close up into "<script>".
	s = stripTags(dropInvisible(s))
	s = html.UnescapeString(s) // &amp; becomes &, after the tags are gone
	// Again: "&lt;script&gt;" decodes to a tag, which a careless site
	// rendering text as HTML would run.
	s = stripTags(dropInvisible(s))

	var b strings.Builder
	space, newlines := false, 0
	for _, r := range s {
		switch {
		case r == '\n':
			newlines++
			space = false
			continue
		case isBidiControl(r), r == utf8.RuneError:
			continue
		case unicode.IsControl(r), unicode.IsSpace(r):
			space = true
			continue
		}
		// Write pending whitespace once, now that real text follows.
		if b.Len() > 0 {
			switch {
			case newlines >= 2:
				b.WriteString("\n\n")
			case newlines == 1:
				b.WriteString("\n")
			case space:
				b.WriteByte(' ')
			}
		}
		space, newlines = false, 0
		b.WriteRune(r)
	}
	return truncate(b.String(), max)
}

// stripTags drops markup: from a "<" that starts a tag (followed by a letter,
// "/", "!" or "?") to the next ">". A lone "<", as in "a < b" or "<3", stays.
// A "<" that would start a tag no ">" closes becomes a space, and the text
// after it stays: "x <y" isn't markup, and the rest of an overview isn't lost.
// The output is plain text, so this only has to remove markup, not
// interpret it.
func stripTags(s string) string {
	var b strings.Builder
	inTag, closes := false, strings.Contains(s, ">")
	for i, r := range s {
		switch {
		case inTag:
			if r == '>' {
				inTag = false
				b.WriteByte(' ') // "a<br>b" reads as "a b"
			}
		case r == '<' && startsTag(s[i+1:]):
			if closes = closes && strings.IndexByte(s[i:], '>') >= 0; closes {
				inTag = true
			} else {
				b.WriteByte(' ')
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func startsTag(rest string) bool {
	r, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsLetter(r) || r == '/' || r == '!' || r == '?'
}

// dropInvisible removes direction controls, characters that show nothing
// (so "ad\u200Bmin" can't pass for "admin") and invalid UTF-8. The
// joiners (U+200C, U+200D) stay: Persian, Indic scripts and emoji need
// them; and tag characters within a flag (U+1F3F4 then tags: England's).
func dropInvisible(s string) string {
	var b strings.Builder
	flag := false
	for _, r := range s {
		tag := r >= 0xE0000 && r <= 0xE007F
		switch {
		case tag && flag:
		case r == utf8.RuneError, isBidiControl(r), isHidden(r), tag:
			continue
		}
		flag = r == 0x1F3F4 || (flag && tag)
		b.WriteRune(r)
	}
	return b.String()
}

// isHidden reports the characters that show nothing and join nothing:
// zero-width space, word joiner and invisible operators, byte order mark,
// soft hyphen, Mongolian vowel separator.
func isHidden(r rune) bool {
	switch {
	case r == 0x200B, r == 0xFEFF, r == 0x00AD, r == 0x180E,
		r >= 0x2060 && r <= 0x2064:
		return true
	}
	return false
}

// isBidiControl reports the invisible characters that change text direction
// and can make a title display as something other than what it is.
func isBidiControl(r rune) bool {
	switch {
	case r >= 0x202A && r <= 0x202E, // embeddings and overrides
		r >= 0x2066 && r <= 0x2069,            // isolates
		r == 0x200E, r == 0x200F, r == 0x061C: // marks
		return true
	}
	return false
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	// Back to where a character starts: not before a mark that belongs
	// to the one before, nor next to a joiner, nor inside a flag.
	for cut > 0 {
		next, _ := utf8.DecodeRuneInString(s[cut:])
		prev, size := utf8.DecodeLastRuneInString(s[:cut])
		if !extends(next) && !isJoiner(prev) && !isJoiner(next) && !(isRegional(next) && oddRegionals(s[:cut])) {
			break
		}
		cut -= size
	}
	return strings.TrimRight(s[:cut], " \n")
}

// extends reports a character that belongs to the one before it: a
// combining mark (an accent, a variation selector), an emoji's skin tone,
// a tag character (within a flag such as England's).
func extends(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) ||
		r >= 0x1F3FB && r <= 0x1F3FF || r >= 0xE0020 && r <= 0xE007F
}

// isJoiner reports the zero-width joiner and non-joiner, which join the
// characters on both sides.
func isJoiner(r rune) bool { return r == 0x200C || r == 0x200D }

// isRegional reports a regional indicator: two make a flag.
func isRegional(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

// oddRegionals reports whether s ends with an odd number of regional
// indicators: cutting there would split a flag.
func oddRegionals(s string) bool {
	n := 0
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if !isRegional(r) {
			break
		}
		n++
		s = s[:len(s)-size]
	}
	return n%2 == 1
}
