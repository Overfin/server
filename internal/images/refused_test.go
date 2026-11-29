package images

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A TMDB image that isn't one Overfin takes is refused on visitors'
// requests too, for a week: TMDB isn't asked again at each one.
func TestTMDBRefusedOnRequests(t *testing.T) {
	f := &fakeImages{serve: func(size, path string) []byte {
		if path == "/poster5432.jpg" {
			return nil
		}
		return []byte("not an image at all")
	}}
	f.start(t)
	p := New(nil, 1<<20)
	ok := func(context.Context) error { return nil }
	poster := TMDBRef{Type: "poster", Path: "/poster9876.jpg"}
	for range 3 {
		if _, _, err := p.TMDB(context.Background(), poster, 400, ok); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("a bad poster: %v", err)
		}
	}
	// Its original and its fallback, once.
	if f.count() != 2 {
		t.Errorf("TMDB asked %d times, want 2", f.count())
	}
	// None there: refused as long.
	gone := TMDBRef{Type: "poster", Path: "/poster5432.jpg"}
	for range 2 {
		if _, _, err := p.TMDB(context.Background(), gone, 400, ok); !errors.Is(err, ErrHidden) {
			t.Fatalf("a missing poster: %v", err)
		}
	}
	if f.count() != 3 {
		t.Errorf("TMDB asked %d times, want 3", f.count())
	}
}

// TMDB failing for a moment (anything but 404) is no refusal: asked
// again next time.
func TestTMDBFailureNotRefused(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	old := tmdbImageBase
	tmdbImageBase = srv.URL + "/"
	t.Cleanup(func() { tmdbImageBase = old })
	p := New(nil, 1<<20)
	ok := func(context.Context) error { return nil }
	poster := TMDBRef{Type: "poster", Path: "/poster1111.jpg"}
	for range 2 {
		if _, _, err := p.TMDB(context.Background(), poster, 400, ok); err == nil || errors.Is(err, ErrHidden) || errors.Is(err, ErrUnsafe) {
			t.Fatalf("TMDB unavailable: %v", err)
		}
	}
	if asked.Load() != 2 {
		t.Errorf("TMDB asked %d times, want 2", asked.Load())
	}
}

// Refusals are bounded: past maxRefused, those expired go, and a new one
// isn't kept while it's still full.
func TestRefusalsBounded(t *testing.T) {
	var r refusals
	for i := range maxRefused + 10 {
		r.add(string(rune(i)), ErrUnsafe)
	}
	if len(r.until) != maxRefused {
		t.Errorf("%d refusals kept", len(r.until))
	}
}
