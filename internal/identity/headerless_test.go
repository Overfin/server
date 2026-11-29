package identity

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Middleware puts what a request resolves to in its context: the
// identity when there is one, the client's address always.
func TestMiddleware(t *testing.T) {
	var got []string
	record := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := FromContext(r.Context())
		got = append(got, fmt.Sprintf("%v %v %s", ok, id.Anonymous, ClientIP(r.Context())))
	})
	for _, res := range []*Resolver{NewHeaderless(), NewAnonymous()} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "203.0.113.50:40000"
		res.Middleware(record).ServeHTTP(httptest.NewRecorder(), req)
	}
	want := []string{"false false 203.0.113.50", "true true 203.0.113.50"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
	// With puts an identity there from elsewhere (a login cookie).
	if id, ok := FromContext(With(context.Background(), Identity{Subject: "s"})); !ok || id.Subject != "s" {
		t.Errorf("with: %+v %v", id, ok)
	}
	if _, ok := FromContext(context.Background()); ok {
		t.Error("an identity from nowhere")
	}
	if ip := ClientIP(context.Background()); ip.IsValid() {
		t.Errorf("a client address from nowhere: %v", ip)
	}
}

// Group names kept: trimmed, the unusable ones dropped, at most 100.
func TestCleanGroups(t *testing.T) {
	if got := CleanGroups([]string{" media ", "", "bad\x07name", strings.Repeat("a", 129), "family"}); strings.Join(got, ",") != "media,family" {
		t.Errorf("cleaned: %q", got)
	}
	many := make([]string, 150)
	for i := range many {
		many[i] = fmt.Sprint("g", i)
	}
	if got := CleanGroups(many); len(got) != 100 || got[99] != "g99" {
		t.Errorf("many: %d", len(got))
	}
	if got := CleanGroups(nil); got == nil || len(got) != 0 {
		t.Errorf("none: %#v", got)
	}
}
