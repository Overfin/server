package connector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A token Pocket ID still lists past its time is gone; deleting one asks
// Pocket ID, one it no longer has being gone already; a group is found past
// the search's first page of near names.
func TestPocketIDSignupTokenLife(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/signup-tokens" && r.Method == http.MethodGet:
			past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
			fmt.Fprintf(w, `{"data":[{"id":"old","prefix":"ab","expiresAt":%q,"usageLimit":3,"usageCount":0},`+
				`{"id":"odd","expiresAt":"yesterday","usageLimit":3,"usageCount":0}],"pagination":{"totalPages":1}}`, past)
		case strings.HasPrefix(r.URL.Path, "/api/signup-tokens/") && r.Method == http.MethodDelete:
			id := strings.TrimPrefix(r.URL.Path, "/api/signup-tokens/")
			if id == "missing" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			deleted = append(deleted, id)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/user-groups":
			if r.URL.Query().Get("pagination[page]") == "1" {
				var near []string
				for i := range 100 {
					near = append(near, fmt.Sprintf(`{"id":"n%d","name":"members-%d"}`, i, i))
				}
				fmt.Fprintf(w, `{"data":[%s],"pagination":{"totalPages":2}}`, strings.Join(near, ","))
				return
			}
			io.WriteString(w, `{"data":[{"id":"g1","name":"members"}],"pagination":{"totalPages":2}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := &PocketID{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}
	ctx := context.Background()
	if _, err := p.FindSignupToken(ctx, "old"); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired: %v", err)
	}
	if tok, err := p.FindSignupToken(ctx, "odd"); err != nil || tok.Token != "" {
		t.Errorf("a time not in RFC 3339: %+v %v", tok, err)
	}
	if err := p.DeleteSignupToken(ctx, "t1"); err != nil || fmt.Sprint(deleted) != "[t1]" {
		t.Errorf("delete: %v %v", err, deleted)
	}
	if err := p.DeleteSignupToken(ctx, "missing"); err != nil {
		t.Errorf("delete one gone: %v", err)
	}
	if id, err := p.groupID(ctx, "members"); err != nil || id != "g1" {
		t.Errorf("group past the first page: %q %v", id, err)
	}
}
