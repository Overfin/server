package images

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/server/internal/media"
)

func allowed(context.Context) error { return nil }

// An original over media.MaxImageBytes gives way to TMDB's ready-made
// size, as one Overfin can't read does.
func TestTMDBOversizeOriginalFallsBack(t *testing.T) {
	small := sizedJPEG(t, 500, 750)
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if strings.HasPrefix(r.URL.Path, "/original/") {
			w.Write(bytes.Repeat([]byte{0}, media.MaxImageBytes+10))
			return
		}
		w.Write(small)
	}))
	defer srv.Close()
	old := tmdbImageBase
	tmdbImageBase = srv.URL + "/"
	defer func() { tmdbImageBase = old }()
	p := New(64 << 20)
	_, _, err := p.TMDB(context.Background(), TMDBRef{Type: "poster", Path: "/abcdefgh.jpg"}, 400, allowed)
	if err != nil {
		t.Errorf("an original too big: %v (asked %v)", err, asked)
	}
}

// One path asked as two types is two images: a logo's PNG isn't served
// as a poster's JPEG.
func TestTMDBCacheKeptByType(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	img.Set(1, 1, color.NRGBA{255, 0, 0, 128})
	var b bytes.Buffer
	png.Encode(&b, img)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(b.Bytes()) }))
	defer srv.Close()
	old := tmdbImageBase
	tmdbImageBase = srv.URL + "/"
	defer func() { tmdbImageBase = old }()
	p := New(64 << 20)
	ref := TMDBRef{Type: "logo", Path: "/abcdefgh.png"}
	if _, _, err := p.TMDB(context.Background(), ref, 250, allowed); err != nil {
		t.Fatal(err)
	}
	ref.Type = "poster"
	data, ct, err := p.TMDB(context.Background(), ref, 210, allowed)
	if err != nil {
		t.Fatal(err)
	}
	_, format, _ := image.DecodeConfig(bytes.NewReader(data))
	if ct != "image/jpeg" || format != "jpeg" {
		t.Errorf("Content-Type %s, body %s", ct, format)
	}
}
