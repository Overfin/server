package personal

import (
	"context"
	"errors"
	"testing"
)

// Plain HTTP carries the password in clear: refused to a public address
// before anything is sent; this machine and the local network are fine
// (the other tests' servers are on 127.0.0.1).
func TestPlainHTTPOnlyNearby(t *testing.T) {
	s, err := NewServer("http://203.0.113.5:8096")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ServerID(context.Background()); !errors.Is(err, ErrPlainPublic) {
		t.Errorf("a public address over http: %v", err)
	}
}
