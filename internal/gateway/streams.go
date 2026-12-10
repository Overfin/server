package gateway

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/overfin/server/internal/edge"
)

// The link carries a fixed number of requests at once, every visitor's
// together (link's maxStreams, 250), and a request holds its stream until
// its answer is read whole. A visitor who opens many and never reads them
// would hold them all, and the site would wait for everyone. So:
//   - one visitor address, and one login, hold at most perVisitor requests
//     to the backend at once; past that, a request waits a moment for one
//     of theirs to end, then gets a 429;
//   - long answers (streams and images) share at most bulkStreams: the
//     rest is kept for the API's calls, small and quick;
//   - an answer the visitor stops reading is cut once no byte of it has
//     gone out for writeIdle (progressWrites), which frees its stream.
//
// Answers from the gateway's cache take no stream, so count for nothing.
const (
	perVisitor  = 32
	bulkStreams = 200
)

var (
	// streamWait is how long a request waits for a stream of its own.
	streamWait = 10 * time.Second
	// writeIdle is how long an answer may go without a byte going out.
	// Generous: a paused player stops reading, and asks again on play.
	writeIdle = 5 * time.Minute
)

type streams struct {
	bulk chan struct{}

	mu   sync.Mutex
	held map[string]*hold
}

// hold is what one address or login holds: a slot per request to the
// backend, and how many requests hold or wait for one (at 0 it's dropped).
type hold struct {
	slots chan struct{}
	users int
}

func newStreams() *streams {
	return &streams{bulk: make(chan struct{}, bulkStreams), held: map[string]*hold{}}
}

// take waits for a slot of key's until ctx or timeout ends.
func (s *streams) take(ctx context.Context, timeout <-chan time.Time, key string) (*hold, bool) {
	s.mu.Lock()
	h := s.held[key]
	if h == nil {
		h = &hold{slots: make(chan struct{}, perVisitor)}
		s.held[key] = h
	}
	h.users++
	s.mu.Unlock()
	select {
	case h.slots <- struct{}{}:
		return h, true
	case <-ctx.Done():
	case <-timeout:
	}
	s.leave(key, h)
	return nil, false
}

func (s *streams) give(key string, h *hold) {
	<-h.slots
	s.leave(key, h)
}

func (s *streams) leave(key string, h *hold) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h.users--
	if h.users == 0 {
		delete(s.held, key)
	}
}

// bulky says whether a route's answers can be long: a playback's streams,
// images.
func bulky(path string) bool {
	return strings.HasPrefix(path, "/api/v1/stream/") || strings.HasPrefix(path, "/api/v1/images/")
}

// Wrap holds back a request past its visitor's, its login's or the long
// answers' share of streams; next is the way to the backend.
func (s *streams) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		timer := time.NewTimer(streamWait)
		defer timer.Stop()
		var keys []string
		if ap, err := netip.ParseAddrPort(ClientAddr(r)); err == nil {
			keys = append(keys, "address "+limitAddr(ap.Addr()).String())
		}
		if login, _, ok := edge.Pair(r); ok {
			// A hash: the login itself isn't kept, even in memory.
			sum := sha256.Sum256([]byte("streams " + login))
			keys = append(keys, "login "+string(sum[:]))
		}
		for _, k := range keys {
			h, ok := s.take(r.Context(), timer.C, k)
			if !ok {
				tooMany(w)
				return
			}
			defer s.give(k, h)
		}
		if bulky(r.URL.Path) {
			select {
			case s.bulk <- struct{}{}:
				defer func() { <-s.bulk }()
			case <-r.Context().Done():
				return
			case <-timer.C:
				tooMany(w)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func tooMany(w http.ResponseWriter) {
	lockDown(w)
	w.Header().Set("Retry-After", "5")
	http.Error(w, "Too many requests. Try again in a moment.", http.StatusTooManyRequests)
}

// progressWrites cuts an answer the visitor stops reading: each write
// (and flush) must go out within writeIdle, and a request starts with that
// much. A long film that keeps being read is never cut.
func progressWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pw := &progressWriter{ResponseWriter: w, rc: http.NewResponseController(w)}
		pw.extend()
		next.ServeHTTP(pw, r)
	})
}

type progressWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func (p *progressWriter) extend() { _ = p.rc.SetWriteDeadline(time.Now().Add(writeIdle)) }

func (p *progressWriter) Write(b []byte) (int, error) {
	p.extend()
	return p.ResponseWriter.Write(b)
}

func (p *progressWriter) FlushError() error {
	p.extend()
	return p.rc.Flush()
}

// Flush is for wrappers that look for http.Flusher (the cache's).
func (p *progressWriter) Flush() { _ = p.FlushError() }

func (p *progressWriter) Unwrap() http.ResponseWriter { return p.ResponseWriter }
