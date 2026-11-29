package images

import (
	"sync"
	"time"
)

// refusedAgain is how long an image TMDB refused (none there, or a bad
// one) waits before it's asked for again.
const refusedAgain = 7 * 24 * time.Hour

// maxRefused is how many refusals are remembered at once: past it, those
// expired are dropped, and while it's still full a new one isn't kept
// (that image is only asked for again, as before any was kept).
const maxRefused = 10_000

// refusals are the TMDB images refused lately, by type and path, with
// the error each was refused with.
type refusals struct {
	mu    sync.Mutex
	until map[string]refusal
}

type refusal struct {
	err   error
	until time.Time
}

func (r *refusals) add(key string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if r.until == nil {
		r.until = map[string]refusal{}
	}
	if _, ok := r.until[key]; !ok && len(r.until) >= maxRefused {
		for k, v := range r.until {
			if now.After(v.until) {
				delete(r.until, k)
			}
		}
		if len(r.until) >= maxRefused {
			return
		}
	}
	r.until[key] = refusal{err: err, until: now.Add(refusedAgain)}
}

// lately is the error key was refused with within refusedAgain; nil
// when it wasn't.
func (r *refusals) lately(key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.until[key]
	if !ok {
		return nil
	}
	if time.Now().After(v.until) {
		delete(r.until, key)
		return nil
	}
	return v.err
}
