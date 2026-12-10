package link

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/overfin/server/internal/outbound"
)

// A paired server that never closes its side of an egress the backend
// is done with doesn't hold it open: the pipe ends a moment after.
func TestEgressEndsAfterTheBackend(t *testing.T) {
	old := egressDrain
	egressDrain = 200 * time.Millisecond
	t.Cleanup(func() { egressDrain = old })
	outbound.AllowLoopback(true)
	t.Cleanup(func() { outbound.AllowLoopback(false) })
	code := ""
	g, addr := gatewayOn(t, t.TempDir(), "1.0", &code)
	b, _ := runBackend(t, t.TempDir(), "1.0")
	code = pairNow(t, b, addr)
	waitConnected(t, g, true)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	held := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		io.Copy(io.Discard, c) // reads until the gateway's FIN, then keeps the conn open, silent
		held <- c
	}()
	// The gateway counts the link up before the backend has saved the
	// pairing: dialed again until it has.
	var c net.Conn
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, err = b.DialEgress(context.Background(), "tcp", ln.Addr().String()); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	c.Write([]byte("hello"))
	c.Close() // the backend is done
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("peer never saw EOF")
	}
	time.Sleep(2 * time.Second)
	if _, ok := g.EgressUsage()[ln.Addr().String()]; !ok {
		t.Error("the backend closed its egress 2 s ago; the gateway still holds the pipe")
	}
}
