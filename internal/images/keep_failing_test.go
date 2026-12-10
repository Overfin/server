package images

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Ten images TMDB always fails on (not a 404), first in the list, don't
// stop every pass before the rest: they're left a while once failed.
func TestKeepFailingDontStarveTheRest(t *testing.T) {
	big := sizedJPEG(t, 600, 900)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/bad") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write(big)
	}))
	t.Cleanup(srv.Close)
	old := tmdbImageBase
	tmdbImageBase = srv.URL + "/"
	t.Cleanup(func() { tmdbImageBase = old })
	dir := t.TempDir()
	p := New(1 << 20)
	p.ArtworkDir = dir
	var wanted []TMDBRef
	for i := range 10 {
		wanted = append(wanted, TMDBRef{Type: "poster", Path: fmt.Sprintf("/bad%07d.jpg", i)})
	}
	wanted = append(wanted, TMDBRef{Type: "poster", Path: "/good123456.jpg"})
	for range 2 {
		p.Keep(context.Background(), wanted, time.Now().Add(-time.Hour))
	}
	if _, err := os.Stat(filepath.Join(dir, "poster", "original", "good123456.jpg")); err != nil {
		t.Errorf("the image behind ten failing ones never kept after 2 passes: %v", err)
	}
}
