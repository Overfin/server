package gateway

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Two stores of one key at once (two visitors missing the same poster)
// each write a file of their own: what's kept is always whole, and no
// file is left half-written beside it.
func TestCacheStoreSameKeyAtOnce(t *testing.T) {
	c := &Cache{Dir: t.TempDir(), Limit: 1 << 30, Logger: quiet}
	c.Load()
	body := []byte(strings.Repeat("x", 1<<20))
	k := cacheKey("/api/v1/images/a", "size=large")
	stop := make(chan struct{})
	short := make(chan int)
	go func() {
		n := 0
		defer func() { short <- n }()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if e, ok := c.lookup(k); ok {
				if st, err := os.Stat(e.file); err == nil && st.Size() != e.size {
					n++
				}
			}
		}
	}()
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 150 {
				c.store(k, body, "image/jpeg", time.Millisecond, [sha256.Size]byte{1})
			}
		}()
	}
	wg.Wait()
	close(stop)
	if n := <-short; n > 0 {
		t.Errorf("a short file under a whole entry, %d times", n)
	}
	left, _ := filepath.Glob(filepath.Join(c.Dir, "*", "*.new*"))
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}
