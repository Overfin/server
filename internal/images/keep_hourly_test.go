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

// As in production: LibraryArtwork waits Every (1 h) after a pass ends
// before the next, so failures recorded during a pass are over an hour old
// when the next starts. Simulated by ageing keepFailed by Every.
func TestKeepFailedLeftBetweenHourlyPasses(t *testing.T) {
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
	for range 3 {
		p.Keep(context.Background(), wanted, time.Now().Add(-time.Hour))
		p.keepMu.Lock()
		for k, at := range p.keepFailed {
			p.keepFailed[k] = at.Add(-time.Hour - time.Second) // the hour LibraryArtwork sleeps
		}
		p.keepMu.Unlock()
	}
	if _, err := os.Stat(filepath.Join(dir, "poster", "original", "good123456.jpg")); err != nil {
		t.Errorf("never kept after 3 hourly passes: %v", err)
	}
}
