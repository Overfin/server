package overfin

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/connector"
	"github.com/overfin/server/internal/seal"
)

// With Pocket ID 3, which lists sign-up tokens without the token, an
// invitation's link is given again from the token Overfin kept, sealed in
// its ID; an ID from before, whose token can't be told, is deleted for a
// new one; dropping one deletes it at Pocket ID.
func TestPocketSignUpsKeepTheToken(t *testing.T) {
	var calls []string
	made := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/api/signup-tokens" && r.Method == http.MethodPost:
			made++
			fmt.Fprintf(w, `{"id":"t%d","token":"secret%d"}`, made, made)
		case r.URL.Path == "/api/signup-tokens":
			io.WriteString(w, `{"data":[{"id":"t1","prefix":"se","usageLimit":3,"usageCount":0},{"id":"old","prefix":"ol","usageLimit":3,"usageCount":0}],"pagination":{"totalPages":1}}`)
		case strings.HasPrefix(r.URL.Path, "/api/signup-tokens/") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	box, _ := seal.New(bytes.Repeat([]byte{7}, 32))
	s := &pocketSignUps{p: &connector.PocketID{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, box: box, issuer: "https://id.example.org"}
	ctx := context.Background()
	until := time.Now().Add(24 * time.Hour)

	link, key, err := s.Link(ctx, "", 3, until)
	if err != nil || link != "https://id.example.org/st/secret1" || strings.Contains(key, "secret1") {
		t.Fatalf("new: %q %q %v", link, key, err)
	}
	if again, key2, err := s.Link(ctx, key, 3, until); err != nil || again != link || key2 != key {
		t.Errorf("again: %q %q %v", again, key2, err)
	}
	if fresh, _, err := s.Link(ctx, "old", 3, until); err != nil || fresh != "https://id.example.org/st/secret2" {
		t.Errorf("an ID from before: %q %v", fresh, err)
	}
	if err := s.Drop(ctx, key); err != nil {
		t.Fatal(err)
	}
	want := "POST /api/signup-tokens, GET /api/signup-tokens, GET /api/signup-tokens, DELETE /api/signup-tokens/old, " +
		"POST /api/signup-tokens, DELETE /api/signup-tokens/t1"
	if got := strings.Join(calls, ", "); got != want {
		t.Errorf("calls:\n%s\nwant\n%s", got, want)
	}
	// Another key can't open it: the token is sealed to this server.
	other, _ := seal.New(bytes.Repeat([]byte{8}, 32))
	if _, token := (&pocketSignUps{box: other}).unkeyed(key); token != "" {
		t.Error("opened with another key")
	}
}
