package emails

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An operator's subject block written over two lines was taken as it is:
// Write succeeded, but mail refuses a subject with a line break when
// sending ("mail: a subject is one line"), so the email was lost. Its
// lines are joined.
func TestSubjectOneLine(t *testing.T) {
	w := newWriter(t)
	w.Dir = t.TempDir()
	src := "{{define \"subject\"}}Confirm\nyour address{{end}}\n{{define \"content\"}}{{.Link}}{{end}}\n{{define \"why\"}}why{{end}}\n"
	if err := os.WriteFile(filepath.Join(w.Dir, "verify.txt"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := w.Write(context.Background(), "verify", "en", Vars{Link: "https://x.example/"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(m.Subject, "\r\n") {
		t.Errorf("subject %q carries a line break: the mail package refuses to send it", m.Subject)
	}
}
