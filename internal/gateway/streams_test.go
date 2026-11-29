package gateway

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// stalled is a backend whose answers to bulky routes never end until
// release is closed, as when visitors never read them.
type stalled struct {
	release chan struct{}
	started chan struct{}
}

func (s *stalled) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if bulky(r.URL.Path) {
		s.started <- struct{}{}
		<-s.release
	}
	w.WriteHeader(http.StatusOK)
}

func streamRequest(path, addr, login string) *http.Request {
	req := httptest.NewRequest("GET", path, nil)
	req.RemoteAddr = addr
	if login != "" {
		req.Header.Set("Cookie", "overfin-login="+login+"; overfin-edge=x")
	}
	return req
}

// holdStreams starts n stalled requests and waits until each holds its
// stream.
func holdStreams(t *testing.T, h http.Handler, s *stalled, n int, req func(i int) *http.Request) *sync.WaitGroup {
	t.Helper()
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.ServeHTTP(httptest.NewRecorder(), req(i))
		}()
	}
	for range n {
		select {
		case <-s.started:
		case <-time.After(5 * time.Second):
			t.Fatal("the stalled requests didn't all start")
		}
	}
	return &wg
}

func shortWait(t *testing.T) {
	old := streamWait
	streamWait = 100 * time.Millisecond
	t.Cleanup(func() { streamWait = old })
}

func status(h http.Handler, req *http.Request) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// One address holds perVisitor streams at most; others still get theirs.
func TestStreamsPerAddress(t *testing.T) {
	shortWait(t)
	s := &stalled{release: make(chan struct{}), started: make(chan struct{}, 1000)}
	h := newStreams().Wrap(s)
	wg := holdStreams(t, h, s, perVisitor, func(i int) *http.Request {
		return streamRequest("/api/v1/stream/t/file", fmt.Sprintf("203.0.113.5:%d", 1000+i), "")
	})
	if got := status(h, streamRequest("/api/v1/me", "203.0.113.5:2000", "")); got != http.StatusTooManyRequests {
		t.Errorf("past its share, the address got %d", got)
	}
	if got := status(h, streamRequest("/api/v1/me", "203.0.113.6:2000", "")); got != http.StatusOK {
		t.Errorf("another address got %d", got)
	}
	close(s.release)
	wg.Wait()
	if got := status(h, streamRequest("/api/v1/me", "203.0.113.5:2000", "")); got != http.StatusOK {
		t.Errorf("once its streams ended, the address got %d", got)
	}
}

// One login holds perVisitor streams at most, from any addresses.
func TestStreamsPerLogin(t *testing.T) {
	shortWait(t)
	s := &stalled{release: make(chan struct{}), started: make(chan struct{}, 1000)}
	h := newStreams().Wrap(s)
	wg := holdStreams(t, h, s, perVisitor, func(i int) *http.Request {
		return streamRequest("/api/v1/stream/t/file", fmt.Sprintf("198.51.100.%d:1000", i+1), "L1")
	})
	if got := status(h, streamRequest("/api/v1/me", "192.0.2.1:1000", "L1")); got != http.StatusTooManyRequests {
		t.Errorf("past its share, the login got %d", got)
	}
	if got := status(h, streamRequest("/api/v1/me", "192.0.2.1:1000", "L2")); got != http.StatusOK {
		t.Errorf("another login got %d", got)
	}
	close(s.release)
	wg.Wait()
}

// Stalled long answers fill their share, never the API's.
func TestStreamsKeepAShareForTheAPI(t *testing.T) {
	shortWait(t)
	s := &stalled{release: make(chan struct{}), started: make(chan struct{}, 1000)}
	st := newStreams()
	h := st.Wrap(s)
	wg := holdStreams(t, h, s, bulkStreams, func(i int) *http.Request {
		return streamRequest("/api/v1/images/x", fmt.Sprintf("198.51.%d.%d:1000", i/200, i%200+1), "")
	})
	if got := status(h, streamRequest("/api/v1/stream/t/file", "192.0.2.1:1000", "")); got != http.StatusTooManyRequests {
		t.Errorf("past the long answers' share, a stream got %d", got)
	}
	if got := status(h, streamRequest("/api/v1/me", "192.0.2.1:1000", "")); got != http.StatusOK {
		t.Errorf("an API call beside them got %d", got)
	}
	close(s.release)
	wg.Wait()
	if len(st.held) != 0 || len(st.bulk) != 0 {
		t.Errorf("left held: %d holds, %d long answers", len(st.held), len(st.bulk))
	}
}

// An answer nobody reads is cut after writeIdle, so its stream is freed.
func TestUnreadAnswerIsCut(t *testing.T) {
	old := writeIdle
	writeIdle = 200 * time.Millisecond
	t.Cleanup(func() { writeIdle = old })
	done := make(chan error, 1)
	srv := httptest.NewServer(progressWrites(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := []byte(strings.Repeat("x", 64<<10))
		for {
			if _, err := w.Write(chunk); err != nil {
				done <- err
				return
			}
		}
	})))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Asks, then never reads.
	io.WriteString(c, "GET /film HTTP/1.1\r\nHost: x\r\n\r\n")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("an answer nobody reads was never cut")
	}
}
