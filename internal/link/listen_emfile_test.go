package link

import (
	"context"
	"net"
	"syscall"
	"testing"
	"time"
)

// Out of file descriptors for a while: the link's listener waits it out
// rather than ending the gateway.
func TestListenSurvivesEMFILE(t *testing.T) {
	code := ""
	g, err := NewGateway(t.TempDir(), "1.0", func() string { return code }, quiet)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.Listen(ctx, addr) }()
	time.Sleep(100 * time.Millisecond)
	var old syscall.Rlimit
	syscall.Getrlimit(syscall.RLIMIT_NOFILE, &old)
	var conns []net.Conn
	// fill the table, leaving the listener unable to accept
	var lim = syscall.Rlimit{Cur: 64, Max: old.Max}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Skip(err)
	}
	for i := 0; i < 200; i++ {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			break
		}
		conns = append(conns, c)
	}
	select {
	case err := <-done:
		syscall.Setrlimit(syscall.RLIMIT_NOFILE, &old)
		for _, c := range conns {
			c.Close()
		}
		t.Errorf("Listen returned %v: no backend can connect again until a restart", err)
	case <-time.After(2 * time.Second):
		syscall.Setrlimit(syscall.RLIMIT_NOFILE, &old)
		for _, c := range conns {
			c.Close()
		}
	}
}
