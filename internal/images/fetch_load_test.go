package images

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Under load: one image asked for many times at once is downloaded once,
// and no more than FetchSlots originals are downloaded at the same time
// (hundreds of pictures opened at once held as many downloads).
func TestTMDBFetchesUnderLoad(t *testing.T) {
	jpg := sampleJPEG(t)
	gate := make(chan struct{})
	var mu sync.Mutex
	asked := map[string]int{}
	var now, most atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[r.URL.Path]++
		mu.Unlock()
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		<-gate
		now.Add(-1)
		w.Write(jpg)
	}))
	defer srv.Close()
	old := tmdbImageBase
	tmdbImageBase = srv.URL + "/"
	defer func() { tmdbImageBase = old }()

	p := New(64 << 20)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 60)
	for i := range 60 {
		path := "/same.jpg"
		if i%2 == 1 {
			path = fmt.Sprintf("/other%02d.jpg", i)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := p.TMDB(ctx, TMDBRef{Type: "poster", Path: path}, 210, allowed)
			errs <- err
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for now.Load() < FetchSlots && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if n := now.Load(); n > FetchSlots {
		t.Errorf("%d downloads at once, over %d", n, FetchSlots)
	}
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := asked["/original/same.jpg"]; n != 1 {
		t.Errorf("one image downloaded %d times", n)
	}
	if m := most.Load(); m > FetchSlots {
		t.Errorf("at most %d downloads at once, over %d", m, FetchSlots)
	}
}
