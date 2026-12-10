package images

import (
	"context"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TMDB's token removed (ForgetKept) while a Keep pass runs: the pass went
// on fetching and writing, and the next, with nothing wanted, never
// deleted what it wrote (rule 80).
func TestKeepStopsWhenForgotten(t *testing.T) {
	big := sizedJPEG(t, 600, 900)
	dir := t.TempDir()
	p := New(1 << 20)
	p.ArtworkDir = dir
	var once sync.Once
	f := &fakeImages{serve: func(size, path string) []byte {
		once.Do(func() {
			if err := p.ForgetKept(); err != nil {
				t.Error(err)
			}
		})
		return big
	}}
	f.start(t)
	wanted := []TMDBRef{{Type: "poster", Path: "/aaaaaaaa1.jpg"}, {Type: "poster", Path: "/bbbbbbbb2.jpg"}}
	p.Keep(context.Background(), wanted, time.Now().Add(-time.Hour))
	p.Keep(context.Background(), nil, time.Now().Add(-time.Hour)) // nothing wanted any more
	var files []string
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if len(files) > 0 {
		t.Errorf("%d kept files left after ForgetKept, e.g. %s", len(files), files[0])
	}
}

// A visitor's image fetched before ForgetKept isn't cached after it.
func TestNotCachedWhenForgotten(t *testing.T) {
	p := New(1 << 20)
	gen := p.generation()
	if err := p.ForgetKept(); err != nil {
		t.Fatal(err)
	}
	p.putSince(gen, "tmdb/poster/x.jpg/342", entry{data: []byte("x"), contentType: "image/jpeg"})
	if _, ok := p.cache.get("tmdb/poster/x.jpg/342"); ok {
		t.Error("cached after ForgetKept")
	}
}
