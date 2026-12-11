package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/link"
)

// imageBackend serves images (immutable), counts full fetches and checks,
// and refuses what deny names.
type imageBackend struct {
	mu      sync.Mutex
	fetches map[string]int
	checks  map[string]int
	deny    map[string]bool
}

func (b *imageBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.deny[r.URL.Path] {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get(link.CheckOnly) != "" {
		b.checks[r.URL.Path]++
		w.WriteHeader(http.StatusNoContent)
		return
	}
	b.fetches[r.URL.Path]++
	w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
	w.Header().Set("Content-Type", "image/jpeg")
	size := 1000
	if strings.Contains(r.URL.Path, "big") {
		size = 50000
	}
	if strings.Contains(r.URL.Path, "huge") {
		size = maxCached + 1
	}
	w.Write([]byte(strings.Repeat("x", size)))
}

func get(h http.Handler, path, login string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Cookie", "overfin-login="+login+"; overfin-edge=x")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func newCache(t *testing.T, limit int64) (*Cache, *imageBackend, http.Handler) {
	c := &Cache{Dir: t.TempDir(), Limit: limit, Logger: quiet}
	c.Load()
	b := &imageBackend{fetches: map[string]int{}, checks: map[string]int{}, deny: map[string]bool{}}
	return c, b, c.Wrap(b)
}

func TestCacheServesWithCheck(t *testing.T) {
	_, b, h := newCache(t, 1<<30)
	if rec := get(h, "/api/v1/images/a?size=large", "L1"); rec.Code != 200 || rec.Body.Len() != 1000 {
		t.Fatalf("first: %d %d", rec.Code, rec.Body.Len())
	}
	// Another session: from the cache, after the backend said it may.
	rec := get(h, "/api/v1/images/a?size=large", "L2")
	if rec.Code != 200 || rec.Body.Len() != 1000 || b.fetches["/api/v1/images/a"] != 1 || b.checks["/api/v1/images/a"] != 1 {
		t.Fatalf("second: %d, fetched %d, checked %d", rec.Code, b.fetches["/api/v1/images/a"], b.checks["/api/v1/images/a"])
	}
	// With the backend's lock-down, as it answers everything.
	if h := rec.Header(); h.Get("Content-Security-Policy") != "default-src 'none'; frame-ancestors 'none'" ||
		h.Get("Referrer-Policy") != "no-referrer" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("from the cache: %v", h)
	}
	// The same session again: its answer is remembered.
	get(h, "/api/v1/images/a?size=large", "L2")
	if b.checks["/api/v1/images/a"] != 1 {
		t.Errorf("checked again: %d", b.checks["/api/v1/images/a"])
	}
	// Refused for a session: 404, though the bytes are cached.
	b.mu.Lock()
	b.deny["/api/v1/images/a"] = true
	b.mu.Unlock()
	if rec := get(h, "/api/v1/images/a?size=large", "L3"); rec.Code != http.StatusNotFound {
		t.Errorf("refused, from the cache: %d", rec.Code)
	}
}

// Only the queries the image route reads, written one way, are cached:
// junk spellings pass on and are kept for nothing, and the same query in
// another order is the same entry.
func TestCacheKeyIgnoresJunkQueries(t *testing.T) {
	c, b, h := newCache(t, 1<<30)
	for _, q := range []string{"width=500&n=1", "width=500&n=2", "width=0500", "width=500&width=500", "size=huge", "width=-1"} {
		get(h, "/api/v1/images/tmdbart_poster_a_jpg?"+q, "L1")
	}
	if _, files := c.inUse(); files != 0 {
		t.Errorf("junk queries kept: %d files", files)
	}
	c.mu.Lock()
	variants := len(c.variants["poster"])
	c.mu.Unlock()
	if variants != 0 {
		t.Errorf("junk queries became sizes to fetch ahead: %d", variants)
	}
	get(h, "/api/v1/images/a?width=500&size=small", "L1")
	get(h, "/api/v1/images/a?size=small&width=500", "L1")
	if b.fetches["/api/v1/images/a"] != 1 {
		t.Errorf("the same query in another order fetched %d times", b.fetches["/api/v1/images/a"])
	}
}

// Widths the backend serves as one (rounded up to a size it makes) are one
// entry, and one size to fetch ahead; an upload's width, whose type the
// path doesn't say, stays as asked.
func TestCacheKeepsServedWidths(t *testing.T) {
	c, b, h := newCache(t, 1<<30)
	poster := "/api/v1/images/tmdbart_poster_abcdefgh_jpg"
	for _, w := range []string{"331", "345", "361"} {
		get(h, poster+"?width="+w, "L1")
	}
	if b.fetches[poster] != 1 {
		t.Errorf("one size fetched %d times", b.fetches[poster])
	}
	frame := "/api/v1/images/epframe_abc"
	get(h, frame+"?width=300", "L1")
	get(h, frame+"?width=320", "L1")
	if b.fetches[frame] != 1 {
		t.Errorf("a frame's size fetched %d times", b.fetches[frame])
	}
	if got := servedWidth("/api/v1/images/titleup_abc", "width=333"); got != "width=333" {
		t.Errorf("an upload's width: %s", got)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.variants["poster"]) != 1 || !c.variants["poster"]["width=361"] {
		t.Errorf("sizes learnt: %v", c.variants["poster"])
	}
}

// What a profile may see changed: every answer kept is forgotten, and the
// next hit is checked again, refused now.
func TestCacheForgetsAccess(t *testing.T) {
	c, b, h := newCache(t, 1<<30)
	get(h, "/api/v1/images/a", "L1")
	get(h, "/api/v1/images/a", "L2") // from the cache, checked once
	b.mu.Lock()
	b.deny["/api/v1/images/a"] = true
	b.mu.Unlock()
	if rec := get(h, "/api/v1/images/a", "L2"); rec.Code != 200 {
		t.Fatalf("its answer kept: %d", rec.Code)
	}
	c.ForgetAccess()
	if rec := get(h, "/api/v1/images/a", "L2"); rec.Code != http.StatusNotFound {
		t.Errorf("after the change: %d", rec.Code)
	}
	// An answer asked before a change isn't kept.
	b.mu.Lock()
	b.deny["/api/v1/images/a"] = false
	b.mu.Unlock()
	c.mu.Lock()
	epoch := c.epoch
	c.mu.Unlock()
	get(h, "/api/v1/images/a", "L4")
	c.mu.Lock()
	kept := len(c.allowed)
	c.mu.Unlock()
	if epoch != 1 || kept != 1 {
		t.Errorf("epoch %d, %d answers kept", epoch, kept)
	}
}

func TestCacheNotSignedInPassesThrough(t *testing.T) {
	_, b, h := newCache(t, 1<<30)
	req := httptest.NewRequest("GET", "/api/v1/images/a", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if b.fetches["/api/v1/images/a"] != 2 {
		t.Errorf("without a session: fetched %d times", b.fetches["/api/v1/images/a"])
	}
}

// Past its limit, the cache drops the least worth first; what many
// sessions asked for stays.
func TestCacheEviction(t *testing.T) {
	c, _, h := newCache(t, 60000)
	// "popular": asked for by essentialAt sessions.
	for i := 0; i < essentialAt; i++ {
		get(h, "/api/v1/images/popular", "S"+strconv.Itoa(i))
	}
	get(h, "/api/v1/images/once", "S0")
	get(h, "/api/v1/images/big1", "S0") // 50,000 bytes
	get(h, "/api/v1/images/big2", "S0") // and 50,000 more: past the limit
	c.mu.Lock()
	_, popular := c.entries[cacheKey("/api/v1/images/popular", "")]
	_, big1 := c.entries[cacheKey("/api/v1/images/big1", "")]
	_, big2 := c.entries[cacheKey("/api/v1/images/big2", "")]
	c.mu.Unlock()
	used, files := c.inUse()
	if !popular || used > 60000 || (big1 && big2) {
		t.Errorf("popular kept %v, big ones kept %v %v, used %d in %d files", popular, big1, big2, used, files)
	}
}

// prefetchBackend serves the prefetch route, counting what it serves.
type prefetchBackend struct {
	mu     sync.Mutex
	served []string
}

func (p *prefetchBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	p.served = append(p.served, r.URL.Path+"?"+r.URL.RawQuery)
	p.mu.Unlock()
	h := http.Header{}
	h.Set("Cache-Control", "private, max-age=604800, immutable")
	h.Set("Content-Type", "image/jpeg")
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("fetched ahead")), Request: r}, nil
}

func TestFetchAhead(t *testing.T) {
	c, b, h := newCache(t, 1<<30)
	// A browser asked for a poster at width 342: the cache learns the size
	// the backend serves for it, 361.
	get(h, "/api/v1/images/tmdbart_poster_old1234567_jpg?width=342", "S1")
	pb := &prefetchBackend{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.FetchAhead(ctx, pb)
	for c.queueReady() == false {
		time.Sleep(10 * time.Millisecond)
	}
	c.Ahead([]string{"/api/v1/images/tmdbart_poster_new1234567_jpg"})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := c.lookup(cacheKey("/api/v1/images/tmdbart_poster_new1234567_jpg", "width=361")); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not fetched ahead; served %v", pb.served)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pb.served) != 1 || pb.served[0] != "/link/v1/artwork/tmdbart_poster_new1234567_jpg?width=361" {
		t.Errorf("asked the backend for %v", pb.served)
	}
	// The first visitor gets it from the disk, after the check.
	rec := get(h, "/api/v1/images/tmdbart_poster_new1234567_jpg?width=342", "S2")
	if rec.Body.String() != "fetched ahead" || b.fetches["/api/v1/images/tmdbart_poster_new1234567_jpg"] != 0 || b.checks["/api/v1/images/tmdbart_poster_new1234567_jpg"] != 1 {
		t.Errorf("served %q, fetched %d, checked %d", rec.Body.String(), b.fetches["/api/v1/images/tmdbart_poster_new1234567_jpg"], b.checks["/api/v1/images/tmdbart_poster_new1234567_jpg"])
	}
}

// An access answer lasts five minutes; then the backend is asked again.
func TestCacheAnswerExpires(t *testing.T) {
	c, b, h := newCache(t, 1<<30)
	get(h, "/api/v1/images/a", "L1")
	get(h, "/api/v1/images/a", "L2")
	c.mu.Lock()
	for k := range c.allowed {
		c.allowed[k] = time.Now().Add(-time.Second)
	}
	c.mu.Unlock()
	get(h, "/api/v1/images/a", "L2")
	if b.checks["/api/v1/images/a"] != 2 {
		t.Errorf("checked %d times", b.checks["/api/v1/images/a"])
	}
}

// Not kept: an image over 16 MiB, a request for part of one; the cache
// starts empty, whatever its folder held.
func TestCacheLimits(t *testing.T) {
	_, b, h := newCache(t, 1<<30)
	get(h, "/api/v1/images/huge", "L1")
	get(h, "/api/v1/images/huge", "L2")
	if b.fetches["/api/v1/images/huge"] != 2 {
		t.Errorf("over the size kept: fetched %d times", b.fetches["/api/v1/images/huge"])
	}
	for range 2 {
		req := httptest.NewRequest("GET", "/api/v1/images/a", nil)
		req.Header.Set("Cookie", "overfin-login=L1; overfin-edge=x")
		req.Header.Set("Range", "bytes=0-9")
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	if b.fetches["/api/v1/images/a"] != 2 {
		t.Errorf("a range from the cache: fetched %d times", b.fetches["/api/v1/images/a"])
	}

	dir := t.TempDir()
	stale := filepath.Join(dir, "ab", "abcdef")
	os.MkdirAll(filepath.Dir(stale), 0o700)
	os.WriteFile(stale, []byte("old"), 0o600)
	c := &Cache{Dir: dir, Limit: 1 << 30, Logger: quiet}
	c.Load()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a file from before the start: %v", err)
	}
}

// A visitor who leaves during the check (the proxy writes nothing then)
// isn't taken as allowed, and nothing is kept for its session.
func TestCacheCheckWithoutAnswer(t *testing.T) {
	c := &Cache{Dir: t.TempDir(), Limit: 1 << 30, Logger: quiet}
	c.Load()
	b := &imageBackend{fetches: map[string]int{}, checks: map[string]int{}, deny: map[string]bool{}}
	silent := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(link.CheckOnly) != "" {
			return // what the proxy's error handler does for a visitor gone
		}
		b.ServeHTTP(w, r)
	})
	h := c.Wrap(silent)
	get(h, "/api/v1/images/a", "L1")
	if rec := get(h, "/api/v1/images/a", "L2"); rec.Code != http.StatusNotFound {
		t.Errorf("no answer to the check: %d", rec.Code)
	}
	c.mu.Lock()
	kept := len(c.allowed)
	c.mu.Unlock()
	if kept != 0 {
		t.Errorf("%d answers kept", kept)
	}
}

// An image the visitor gets as it comes; one cut short (the visitor left,
// or less than the backend said) is never kept.
func TestCacheKeepsOnlyWhole(t *testing.T) {
	c := &Cache{Dir: t.TempDir(), Limit: 1 << 30, Logger: quiet}
	c.Load()
	short := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Length", "2000")
		w.Write([]byte(strings.Repeat("x", 1000)))
	})
	h := c.Wrap(short)
	if rec := get(h, "/api/v1/images/cut", "L1"); rec.Body.Len() != 1000 {
		t.Fatalf("passed on: %d", rec.Body.Len())
	}
	if _, ok := c.lookup(key(httptest.NewRequest("GET", "/api/v1/images/cut", nil))); ok {
		t.Error("a cut image was kept")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("GET", "/api/v1/images/a", nil).WithContext(ctx)
	req.Header.Set("Cookie", "overfin-login=L1; overfin-edge=x")
	b := &imageBackend{fetches: map[string]int{}, checks: map[string]int{}, deny: map[string]bool{}}
	c.Wrap(b).ServeHTTP(httptest.NewRecorder(), req)
	if _, ok := c.lookup(key(req)); ok {
		t.Error("kept for a visitor who left")
	}
}

// A check refused for another reason than access (the backend busy or
// down, the streams' limit) gives its own answer for a cached image, not
// a 404 that shows it broken.
func TestCacheCheckBusy(t *testing.T) {
	c := &Cache{Dir: t.TempDir(), Limit: 1 << 30, Logger: quiet}
	c.Load()
	b := &imageBackend{fetches: map[string]int{}, checks: map[string]int{}, deny: map[string]bool{}}
	busy := false
	h := c.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if busy && r.Header.Get(link.CheckOnly) != "" {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		b.ServeHTTP(w, r)
	}))
	get(h, "/api/v1/images/a", "L1")
	busy = true
	if rec := get(h, "/api/v1/images/a", "L2"); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
		t.Errorf("busy: %d %v", rec.Code, rec.Header())
	}
}

// inUse is how many bytes the cache holds, and how many files.
func (c *Cache) inUse() (int64, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used, len(c.entries)
}
