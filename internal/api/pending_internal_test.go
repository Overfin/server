package api

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"
)

// One client asking for logins over and over pushes out its own oldest,
// not anyone else's.
func TestPendingPerClient(t *testing.T) {
	a := &Auth{pending: map[string]pendingAuth{}}
	start := time.Now()
	a.pending["b"] = pendingAuth{From: "198.51.100.2", Started: start}
	for i := range maxPendingFrom {
		a.pending[fmt.Sprint("a", i)] = pendingAuth{From: "198.51.100.1", Started: start.Add(time.Duration(i+1) * time.Second)}
	}
	a.evictOldest(func(v pendingAuth) bool { return v.From == "198.51.100.1" }, maxPendingFrom)
	if _, ok := a.pending["a0"]; ok {
		t.Error("the client's oldest stayed")
	}
	if _, ok := a.pending["b"]; !ok {
		t.Error("another client's went")
	}
	if a.makeRoom("198.51.100.3"); len(a.pending) != maxPendingFrom {
		t.Errorf("under the total cap, %d left", len(a.pending))
	}

	// The map kept full from many clients: a new login evicts from the
	// one holding the most, not the oldest overall (a person's, waiting
	// on their provider's page).
	a.pending = map[string]pendingAuth{"person": {From: "203.0.113.7", Started: start}}
	for i := 1; len(a.pending) < maxPending; i++ {
		from := fmt.Sprintf("2001:db8:%x::/64", i/maxPendingFrom)
		a.pending[fmt.Sprint("x", i)] = pendingAuth{From: from, Started: start.Add(time.Duration(i) * time.Millisecond)}
	}
	a.makeRoom("192.0.2.1")
	if _, ok := a.pending["person"]; !ok || len(a.pending) != maxPending-1 {
		t.Errorf("the person's login went (%d left)", len(a.pending))
	}

	// An IPv6 connection's whole /64 is one client.
	x, y := netip.MustParseAddr("2001:db8:1:2::1"), netip.MustParseAddr("2001:db8:1:2:ffff::9")
	if clientFrom(x) != clientFrom(y) || clientFrom(x) == clientFrom(netip.MustParseAddr("2001:db8:1:3::1")) {
		t.Errorf("IPv6: %s %s", clientFrom(x), clientFrom(y))
	}
	if clientFrom(netip.MustParseAddr("::ffff:198.51.100.1")) != "198.51.100.1" {
		t.Error("IPv4 in IPv6")
	}
}

// A re-check waiting its turn leaves when its request ends (a browser
// that gave up), not when the one before it is done.
func TestRecheckLockWaitsWithinTheRequest(t *testing.T) {
	var l ctxLock
	if !l.lock(context.Background()) {
		t.Fatal("not taken")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if l.lock(ctx) {
		t.Error("taken twice")
	}
	l.unlock()
	if !l.lock(context.Background()) {
		t.Error("not taken once given back")
	}
}
