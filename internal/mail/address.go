package mail

import (
	"net/mail"
	"strings"
	"unicode/utf8"
)

// CleanAddress accepts one plain email address, which it returns trimmed
// and in lower case, as every email is kept:
// valid UTF-8, at most 254 bytes, read back whole by net/mail (no name, no
// list, nothing a header could be split with), with a dot in its domain,
// which is a name (not [127.0.0.1]).
// Every place that takes a person's address checks it this one way, so an
// address the control panel accepts is one its person can sign in with.
func CleanAddress(s string) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > 254 {
		return "", false
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || !strings.Contains(s[strings.LastIndexByte(s, '@'):], ".") || literal(s) {
		return "", false
	}
	return s, true
}

// literal says whether an address's domain is an address literal
// ("a@[127.0.0.1]"), not a name.
func literal(address string) bool {
	return strings.HasPrefix(address[strings.LastIndexByte(address, '@')+1:], "[")
}
