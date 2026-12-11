package link

import (
	"context"
	"testing"
	"time"
)

// A pairing whose answer the backend never heard (the connection lost on
// its last line): the backend, trying again with the code the gateway
// spent, is paired, not refused for a used code.
func TestPairingAnswerLost(t *testing.T) {
	code := ""
	g, addr := gatewayOn(t, t.TempDir(), "1.0", &code)
	b, err := NewBackend(t.TempDir(), "1.0", backendHandler, quiet)
	if err != nil {
		t.Fatal(err)
	}
	code = pairNow(t, b, addr)
	before, err := b.load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.connect(ctx, before) }()
	waitConnected(t, g, true)
	cancel()
	<-done
	waitConnected(t, g, false)
	// As if the answer had been lost: the backend still holds the code,
	// and no gateway key.
	if err := b.save(before); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- b.connect(ctx, before) }()
	select {
	case err := <-done:
		t.Fatalf("trying again: %v", err)
	case <-time.After(3 * time.Second):
		if !g.Status().Connected {
			t.Fatal("not connected")
		}
	}
}

// -unpair, run beside a backend connected to its gateway, ends the
// connection there and then, not when it next drops.
func TestUnpairCutsTheLink(t *testing.T) {
	was := pairingCheckEvery
	pairingCheckEvery = 50 * time.Millisecond
	t.Cleanup(func() { pairingCheckEvery = was })
	code := ""
	g, addr := gatewayOn(t, t.TempDir(), "1.0", &code)
	bdir := t.TempDir()
	b, _ := runBackend(t, bdir, "1.0")
	code = pairNow(t, b, addr)
	waitConnected(t, g, true)
	other, err := NewBackend(bdir, "1.0", backendHandler, quiet) // the -unpair run
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Unpair(); err != nil {
		t.Fatal(err)
	}
	waitConnected(t, g, false)
}
