package overfin

import (
	"bytes"
	"context"
	"encoding/json"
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
	if _, token, _, _ := (&pocketSignUps{box: other}).unkeyed(key); token != "" {
		t.Error("opened with another key")
	}
}

// fakePocket is Pocket ID's sign-up tokens: their limits and how many
// people used each.
type fakePocket struct {
	limit, count map[string]int
	made         []int
	deleted      []string
}

func (f *fakePocket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/signup-tokens" && r.Method == http.MethodPost:
		var in struct{ UsageLimit int }
		json.NewDecoder(r.Body).Decode(&in)
		id := fmt.Sprintf("t%d", len(f.made)+1)
		f.made = append(f.made, in.UsageLimit)
		f.limit[id] = in.UsageLimit
		fmt.Fprintf(w, `{"id":%q,"token":"secret-%s"}`, id, id)
	case r.URL.Path == "/api/signup-tokens":
		var data []map[string]any
		for id, l := range f.limit {
			data = append(data, map[string]any{"id": id, "usageLimit": l, "usageCount": f.count[id]})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data, "pagination": map[string]int{"totalPages": 1}})
	case strings.HasPrefix(r.URL.Path, "/api/signup-tokens/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(r.URL.Path, "/api/signup-tokens/")
		f.deleted = append(f.deleted, id)
		delete(f.limit, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// Pocket ID takes 100 uses a token at most: an invitation for 250 gets a
// token of 100, then, each spent, another of 100 and one of 50, then no
// link; one without a limit gets a new token of 100 each time; an ID from
// before the count, spent, ends a limited invitation's links.
func TestPocketSignUpsPast100(t *testing.T) {
	f := &fakePocket{limit: map[string]int{}, count: map[string]int{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	box, _ := seal.New(bytes.Repeat([]byte{7}, 32))
	s := &pocketSignUps{p: &connector.PocketID{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}, box: box, issuer: "https://id.example.org"}
	ctx := context.Background()
	until := time.Now().Add(24 * time.Hour)
	spend := func(key string) {
		id, _, _, _ := s.unkeyed(key)
		f.count[id] = f.limit[id]
	}

	link, key, err := s.Link(ctx, "", 250, until)
	if err != nil || link != "https://id.example.org/st/secret-t1" {
		t.Fatalf("first: %q %v", link, err)
	}
	spend(key)
	if link, key, err = s.Link(ctx, key, 250, until); err != nil || link != "https://id.example.org/st/secret-t2" {
		t.Fatalf("after 100: %q %v", link, err)
	}
	spend(key)
	// Overfin counts 240 left (10 signed in): more than the 50 left here.
	if link, key, err = s.Link(ctx, key, 240, until); err != nil || link != "https://id.example.org/st/secret-t3" {
		t.Fatalf("after 200: %q %v", link, err)
	}
	spend(key)
	if link, again, err := s.Link(ctx, key, 240, until); err != nil || link != "" || again != key {
		t.Errorf("after 250: %q %v", link, err)
	}
	if fmt.Sprint(f.made) != "[100 100 50]" || fmt.Sprint(f.deleted) != "[t1 t2]" {
		t.Errorf("made %v, deleted %v", f.made, f.deleted)
	}
	// Overfin's own count lower than what's left here: it wins.
	f.made = nil
	_, key, _ = s.Link(ctx, "", 250, until)
	spend(key)
	if _, _, err = s.Link(ctx, key, 30, until); err != nil || fmt.Sprint(f.made) != "[100 30]" {
		t.Errorf("Overfin's count lower: made %v, %v", f.made, err)
	}

	// No limit.
	f.made = nil
	_, key, _ = s.Link(ctx, "", 0, until)
	for range 2 {
		spend(key)
		if link, key, err = s.Link(ctx, key, 0, until); err != nil || link == "" {
			t.Fatalf("no limit: %q %v", link, err)
		}
	}
	if fmt.Sprint(f.made) != "[100 100 100]" {
		t.Errorf("no limit: made %v", f.made)
	}

	// From before the count ("s1."), spent: a limited invitation ends.
	_, key, _ = s.Link(ctx, "", 5, until)
	id, token, _, _ := s.unkeyed(key)
	old := "s1." + id + "." + strings.SplitN(key, ".", 4)[3]
	if _, tok, _, _ := s.unkeyed(old); tok != token {
		t.Fatal("an ID from before isn't read")
	}
	spend(key)
	if link, _, err := s.Link(ctx, old, 5, until); err != nil || link != "" {
		t.Errorf("from before, spent: %q %v", link, err)
	}
}
