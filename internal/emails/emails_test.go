package emails

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

func newWriter(t *testing.T) *Writer {
	t.Helper()
	box, _ := seal.New(bytes.Repeat([]byte{1}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Writer{Store: st, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// Every language has every sentence English has.
func TestTexts(t *testing.T) {
	for lang, set := range texts {
		for key := range texts["en"] {
			if _, ok := set[key]; !ok {
				t.Errorf("%s: %s missing", lang, key)
			}
		}
	}
}

// Overfin's own brand: its banner on top, no "Powered by"; the reader's
// language, regional or not.
func TestWrite(t *testing.T) {
	w := newWriter(t)
	ctx := context.Background()
	m, err := w.Write(ctx, "verify", "fr-CA", Vars{Link: "https://media.example.org/signin#verify=abc"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Confirmez votre adresse" || strings.Contains(m.Subject, "abc") {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{"Pour finir de créer votre compte sur Overfin, confirmez votre adresse :",
		"https://media.example.org/signin#verify=abc", "Ce lien est valide pendant 24 heures."} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "Propulsé") || strings.Contains(m.HTML, "cid:overfin") {
		t.Error("Powered by, with Overfin's own brand")
	}
	if !strings.Contains(m.HTML, `src="cid:banner"`) || !strings.Contains(m.HTML, "#0c0d11") || len(m.Images) != 1 || m.Images[0].ID != "banner" {
		t.Errorf("html: %d images\n%s", len(m.Images), m.HTML)
	}
	if m, _ := w.Write(ctx, "test", "de-DE", Vars{}); m.Subject != "Overfin can send emails" {
		t.Errorf("a language without texts: %q", m.Subject)
	}
}

// The operator's brand: their name, and their banner when it's a picture
// email apps show, with "Powered by Overfin"; else Overfin's banner, alone.
func TestWriteCustom(t *testing.T) {
	w := newWriter(t)
	ctx := context.Background()
	w.Store.(*store.Store).SetBranding(ctx, true, "Riverside")
	m, err := w.Write(ctx, "reset", "en-CA", Vars{Link: "https://media.example.org/reset#reset=abc"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Text, "on Riverside:") || strings.Contains(m.Text, "Powered by") || strings.Contains(m.HTML, "Powered by") ||
		!strings.Contains(m.HTML, `src="cid:banner"`) || len(m.Images) != 1 || !bytes.Equal(m.Images[0].Data, overfinLight) {
		t.Errorf("no banner, Overfin's: %d images\n%s\n%s", len(m.Images), m.Text, m.HTML)
	}
	riverside := append([]byte(nil), overfinDark...)
	w.Store.(*store.Store).SetBrandingFile(ctx, "banner-dark", "image/png", riverside, time.Now())
	m, _ = w.Write(ctx, "reset", "en-CA", Vars{Link: "https://media.example.org/reset#reset=abc"})
	if len(m.Images) != 2 || !strings.Contains(m.HTML, `src="cid:banner"`) || !strings.Contains(m.HTML, `src="cid:overfin"`) || !bytes.Equal(m.Images[1].Data, riverside) ||
		!strings.Contains(m.Text, "Powered by Overfin") {
		t.Errorf("with a banner: %d images", len(m.Images))
	}
}

// The operator's templates: for one language, or every one; one that
// fails leaves Overfin's in its place.
func TestOperatorTemplates(t *testing.T) {
	w := newWriter(t)
	w.Dir = t.TempDir()
	ctx := context.Background()
	os.WriteFile(filepath.Join(w.Dir, "verify.fr.txt"), []byte(`{{define "subject"}}Adresse pour {{.Site}}{{end}}{{define "content"}}Lien : {{.Link}}{{end}}{{define "why"}}.{{end}}`), 0o600)
	if m, _ := w.Write(ctx, "verify", "fr-CA", Vars{Link: "L1"}); m.Subject != "Adresse pour Overfin" || !strings.HasPrefix(m.Text, "Lien : L1") {
		t.Errorf("French: %q %q", m.Subject, m.Text)
	}
	if m, _ := w.Write(ctx, "verify", "en-US", Vars{Link: "L1"}); m.Subject != "Confirm your address" {
		t.Errorf("English: %q", m.Subject)
	}
	if w.Origin("verify", ".txt", "fr-CA") != "verify.fr.txt" || w.Origin("verify", ".html", "fr-CA") != "" {
		t.Error("origins")
	}
	os.WriteFile(filepath.Join(w.Dir, "verify.html"), []byte(`{{define "content"}}{{.Nope}}{{end}}`), 0o600)
	if m, err := w.Write(ctx, "verify", "en-US", Vars{Link: "https://x/L2"}); err != nil || !strings.Contains(m.HTML, "https://x/L2") {
		t.Errorf("a broken template: %v", err)
	}
}

// The admins' notice of a new account says which invitation it came from,
// when it came from one, and reads as before otherwise.
func TestJoinedInvitation(t *testing.T) {
	w := newWriter(t)
	ctx := context.Background()
	m, err := w.Write(ctx, "joined", "fr-CA", Vars{Name: "bob@example.org", Invitation: "Bob"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Un compte a été créé avec l’invitation Bob" || !strings.Contains(m.Text, "avec l’invitation Bob : bob@example.org.") ||
		!strings.Contains(m.HTML, "l’invitation Bob") {
		t.Errorf("from an invitation: %q\n%s", m.Subject, m.Text)
	}
	if m, _ := w.Write(ctx, "joined", "en", Vars{Name: "sam@example.org"}); m.Subject != "sam@example.org has an account on Overfin" || strings.Contains(m.Text, "invitation") {
		t.Errorf("without one: %q\n%s", m.Subject, m.Text)
	}
}

// French writes "de" as "d’" before a vowel: d’Overfin, de Cinéclub.
func TestElide(t *testing.T) {
	for _, c := range []struct{ value, want string }{
		{"Overfin", "un administrateur d’Overfin"},
		{"Écran", "un administrateur d’Écran"},
		{"Cinéclub", "un administrateur de Cinéclub"},
		{"", "un administrateur de "},
	} {
		if got := strings.ReplaceAll(elide("un administrateur de {site}", "{site}", c.value), "{site}", c.value); got != c.want {
			t.Errorf("%q: got %q, want %q", c.value, got, c.want)
		}
	}
}

// A pairing code to another server's operator: the code whole, what it
// leads to (a group by its name), until when it works, and never a
// fingerprint to compare by email.
func TestPairingCode(t *testing.T) {
	w := newWriter(t)
	ctx := context.Background()
	code := "msfp-pair-0.AAAA_bbb-CCC"
	when := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	m, err := w.Write(ctx, "code", "en", Vars{Code: code, Date: when})
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "A code to pair your server with Overfin" {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{code, "This code works until November 27, 2026.", "never by email"} {
		if !strings.Contains(m.Text, want) || !strings.Contains(m.HTML, want) {
			t.Errorf("lacks %q:\n%s", want, m.Text)
		}
	}
	m, err = w.Write(ctx, "code", "fr", Vars{Code: code, Group: "Les amis", Date: when})
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Une invitation au groupe Les amis, de la part d’Overfin" {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{"L’opérateur d’Overfin invite votre serveur au groupe Les amis.", code, "jusqu’au 27 novembre 2026"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("lacks %q:\n%s", want, m.Text)
		}
	}
}

// The request notice says who asks for what, in each of its three forms,
// and carries no link.
func TestRequestNotice(t *testing.T) {
	w := newWriter(t)
	for asks, want := range map[string]string{
		"pair":   "The server Old asks to pair with",
		"join":   "The server Old asks to join the group Family.",
		"member": "The server Old, new in the group Family, asks to pair with",
	} {
		m, err := w.write(context.Background(), "request", "en", Vars{Asks: asks, Name: "Old", Group: "Family"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(m.Text, want) || strings.Contains(m.Text, "http") {
			t.Errorf("%s: %q", asks, m.Text)
		}
	}
}
