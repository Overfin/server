package mail

import (
	"bytes"
	"net/mail"
	"strings"
	"testing"
)

// RFC 5322 2.1.1: a line holds at most 998 bytes. An ASCII subject isn't
// encoded, and subject() folded only encoded ones.
func TestLongASCIISubject(t *testing.T) {
	from := &mail.Address{Address: "a@example.org"}
	to := &mail.Address{Address: "b@example.org"}
	msg, err := message(from, to, Message{Subject: strings.Repeat("word ", 250), Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(msg, []byte("\r\n")) {
		if len(line) > 998 {
			t.Fatalf("a %d-byte line: %.40q…", len(line), line)
		}
	}
}

// Folded, a subject reads back as it was.
func TestFoldSpacesUnfolds(t *testing.T) {
	for _, s := range []string{"", "Short", strings.Repeat("word ", 250), "a  b " + strings.Repeat("x", 100) + " c"} {
		if got := strings.ReplaceAll(foldSpaces(s), "\r\n", ""); got != s {
			t.Errorf("%q unfolds to %q", s, got)
		}
	}
}
