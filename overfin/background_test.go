package overfin

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// Shutdown waits for the background work to end after its context did
// (a write finishing), and no longer than its limit for one that doesn't.
func TestWaitBackground(t *testing.T) {
	sh := &shared{}
	ctx, cancel := context.WithCancel(context.Background())
	var wrote atomic.Bool
	sh.background(func() {
		<-ctx.Done()
		time.Sleep(100 * time.Millisecond) // the write in flight
		wrote.Store(true)
	})
	cancel()
	if !sh.waitBackground(5*time.Second) || !wrote.Load() {
		t.Fatal("didn't wait for the write in flight")
	}

	stuck := make(chan struct{})
	defer close(stuck)
	sh.background(func() { <-stuck })
	start := time.Now()
	if sh.waitBackground(200 * time.Millisecond) {
		t.Error("work that never ended ended")
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("waited %v", waited)
	}
}
