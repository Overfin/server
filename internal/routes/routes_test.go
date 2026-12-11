package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCheckPattern(t *testing.T) {
	tests := []struct {
		pattern string
		ok      bool
	}{
		{"GET /api/v1/items/{id}", true},
		{"POST /api/v1/playback/{session}/progress", true},
		{"/api/v1/items", false}, // no method
		{"PATCH /api/v1/profiles/{id}", true},
		{"HEAD /api/v1/items", false},      // method not allowed
		{"GET /items", false},              // outside /api/v1/
		{"GET /api/items", false},          // unversioned
		{"GET /api/v1/", false},            // whole subtree
		{"GET /api/v1/library/", false},    // whole subtree
		{"GET /api/v1/{rest...}", false},   // catch-all
		{"GET /api/v1/x/{path...}", false}, // catch-all
	}
	for _, tt := range tests {
		err := checkPattern(tt.pattern)
		if (err == nil) != tt.ok {
			t.Errorf("checkPattern(%q) error = %v, want ok = %v", tt.pattern, err, tt.ok)
		}
	}
}

type fakeSet struct {
	name    string
	pattern string
}

func (f fakeSet) Name() string { return f.name }

func (f fakeSet) Register(r *Registrar) error {
	return r.HandleFunc(f.pattern, func(http.ResponseWriter, *http.Request) {})
}

func TestLoadRejectsDuplicateRoutes(t *testing.T) {
	r := NewRegistrar(http.NewServeMux(), func(h http.Handler) http.Handler { return h })
	err := r.Load(
		fakeSet{"a", "GET /api/v1/things"},
		fakeSet{"b", "GET /api/v1/things"},
	)
	if err == nil {
		t.Fatal("expected an error for a duplicate route")
	}
	if got := r.Routes()["GET /api/v1/things"]; got != "a" {
		t.Errorf("route owner = %q, want %q", got, "a")
	}
}

// Two patterns that overlap (neither more specific): an error, not
// ServeMux's panic.
func TestOverlappingRoutesAnError(t *testing.T) {
	r := NewRegistrar(http.NewServeMux(), func(h http.Handler) http.Handler { return h })
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if err := r.Handle("GET /api/v1/things/{id}/x", ok); err != nil {
		t.Fatal(err)
	}
	if err := r.Handle("GET /api/v1/things/a/{name}", ok); err == nil {
		t.Error("an overlapping route was accepted")
	}
	if _, ok := r.Routes()["GET /api/v1/things/a/{name}"]; ok {
		t.Error("the refused route is listed")
	}
}

func TestHandleProtectsAndHandlePublicDoesNot(t *testing.T) {
	protected := map[string]bool{}
	mux := http.NewServeMux()
	r := NewRegistrar(mux, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			protected[req.URL.Path] = true
			h.ServeHTTP(w, req)
		})
	})
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if err := r.Handle("GET /api/v1/private", noop); err != nil {
		t.Fatal(err)
	}
	if err := r.HandlePublic("GET /api/v1/open", noop); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/private", "/api/v1/open"} {
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
	}
	if !protected["/api/v1/private"] {
		t.Error("Handle did not wrap the route with protection")
	}
	if protected["/api/v1/open"] {
		t.Error("HandlePublic wrapped the route with protection")
	}
	if r.IsPublic("GET /api/v1/private") || !r.IsPublic("GET /api/v1/open") {
		t.Error("IsPublic is wrong")
	}
}

// Navigation routes: a fixed path, or one ending in a code.
func TestNavigationCodes(t *testing.T) {
	r := NewRegistrar(http.NewServeMux(), func(h http.Handler) http.Handler { return h })
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, p := range []string{"GET /api/v1/signin", "GET /api/v1/invite/{code}"} {
		if err := r.HandleNavigation(p, ok); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"GET /api/v1/{x}/invite", "GET /api/v1/a/{b}/{c}", "GET /api/v1/files/{rest...}", "POST /api/v1/x/{code}",
		"GET /api/v1/{code}"} {
		if err := r.HandleNavigation(p, ok); err == nil {
			t.Errorf("%s was accepted", p)
		}
	}
	for path, want := range map[string]bool{"/api/v1/signin": true, "/api/v1/invite/abc": true, "/api/v1/invite/": false,
		"/api/v1/invite/a/b": false, "/api/v1/signin/x": false} {
		if r.IsNavigation(path) != want {
			t.Errorf("IsNavigation(%s) = %v", path, !want)
		}
	}
}

// One fixed path of a public GET route may answer any site; nothing else.
func TestAllowCrossSite(t *testing.T) {
	r := NewRegistrar(http.NewServeMux(), func(h http.Handler) http.Handler { return h })
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	_ = r.HandlePublic("GET /api/v1/files/{kind}", ok)
	_ = r.HandlePublic("POST /api/v1/notes/{kind}", ok)
	_ = r.Handle("GET /api/v1/mine/{kind}", ok)
	if err := r.AllowCrossSite("/api/v1/files/logo"); err != nil {
		t.Error(err)
	}
	for _, path := range []string{"/api/v1/files/{kind}", "/api/v1/notes/a", "/api/v1/mine/a", "/api/v1/none"} {
		if err := r.AllowCrossSite(path); err == nil {
			t.Errorf("%s was allowed", path)
		}
	}
	for path, want := range map[string]bool{"/api/v1/files/logo": true, "/api/v1/files/other": false, "/api/v1/mine/a": false} {
		if r.IsCrossSite(path) != want {
			t.Errorf("IsCrossSite(%s) = %v", path, !want)
		}
	}
}

// Slow requests are told by route, with their last note, streams aside.
func TestSlowRequests(t *testing.T) {
	mux := http.NewServeMux()
	reg := NewRegistrar(mux, func(h http.Handler) http.Handler { return h })
	var told, notes []string
	reg.Slow, reg.SlowAfter = func(pattern string, _ time.Duration, note string) {
		told, notes = append(told, pattern), append(notes, note)
	}, 5*time.Millisecond
	slow := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		Note(r.Context(), "first")
		Note(r.Context(), "made")
		time.Sleep(10 * time.Millisecond)
	})
	Note(context.Background(), "outside a request: nothing")
	reg.HandlePublic("GET /api/v1/slow/{id}", slow)
	reg.HandlePublic("GET /api/v1/stream/{ticket}/file", slow)
	reg.HandlePublic("GET /api/v1/fast", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, path := range []string{"/api/v1/slow/secret-title", "/api/v1/stream/t/file", "/api/v1/fast"} {
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
	}
	if len(told) != 1 || told[0] != "GET /api/v1/slow/{id}" || notes[0] != "made" {
		t.Errorf("told: %v %v", told, notes)
	}
}
