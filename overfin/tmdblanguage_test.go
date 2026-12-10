package overfin

import (
	"bytes"
	"context"
	"testing"

	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/store/storetest"
)

// The TMDB language read once, then a read that fails: the language as
// last read, not none (TMDB answering in English, kept for months).
func TestTMDBLanguageKeptOnReadFailure(t *testing.T) {
	box, _ := seal.New(bytes.Repeat([]byte{5}, 32))
	st, err := store.Open(context.Background(), storetest.Path(t), box)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTMDBLanguage(context.Background(), "fr-CA"); err != nil {
		t.Fatal(err)
	}
	c, err := tmdbClient(st, "eyJhbGciOiJIUzI1NiJ9.eyJ0ZXN0Ijp0cnVlfQ.test-signature-for-overfin")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Language(); got != "fr-CA" {
		t.Fatalf("read: %q", got)
	}
	st.Close() // every read fails now
	if got := c.Language(); got != "fr-CA" {
		t.Errorf("a failed read: %q, want the language last read", got)
	}
}
