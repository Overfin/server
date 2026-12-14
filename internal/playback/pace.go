package playback

import (
	"context"
	"sync"
	"time"
)

// DefaultDownloadKbps is each download's speed when downloads are allowed
// and no speed is given, for paired servers (federation's limits) and the
// server's own accounts (their template's) alike: transfers are always
// paced, 10 Mbit/s, which leaves a home connection's upload room for
// streams and still saves an 8 GB film in under two hours.
const DefaultDownloadKbps = 10_000

// Pacer paces a download's bytes at its speed cap (MSFP Media playing 6,
// fetching 4.3), as the MSFP engine paces paired servers' downloads: over
// any 10 seconds, never more than the cap allows, all the ticket's reads
// together; it slows the body, never refuses. It lets a second's worth
// through at once and refills at nine tenths of the cap, so that a
// second's burst and nine seconds' refill stay within ten seconds' worth.
type Pacer struct {
	mu     sync.Mutex
	rate   float64 // bytes per second
	tokens float64
	last   time.Time
	// now is the clock (time.Now; tests set their own).
	now func() time.Time
}

// NewPacer paces at kbps kbit/s.
func NewPacer(kbps int) *Pacer {
	rate := float64(kbps) * 1000 / 8
	return &Pacer{rate: rate, tokens: rate, last: time.Now(), now: time.Now}
}

// Take waits until n bytes may go, or ctx is done.
func (p *Pacer) Take(ctx context.Context, n int) error {
	p.mu.Lock()
	now := p.now()
	if now.After(p.last) {
		p.tokens = min(p.rate, p.tokens+now.Sub(p.last).Seconds()*p.rate*0.9)
		p.last = now
	}
	p.tokens -= float64(n)
	debt := -p.tokens
	p.mu.Unlock()
	if debt <= 0 {
		return nil
	}
	t := time.NewTimer(time.Duration(debt / (p.rate * 0.9) * float64(time.Second)))
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
