package identity

import (
	"net/http/httptest"
	"testing"
)

// The client address is the connection's, whatever forwarded headers say;
// an IPv4 address through an IPv6 socket reads as IPv4.
func TestClientIP(t *testing.T) {
	for peer, want := range map[string]string{
		"203.0.113.50:40000":         "203.0.113.50",
		"[::ffff:198.51.100.7]:4000": "198.51.100.7",
		"[2001:db8::1]:4000":         "2001:db8::1",
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", "192.0.2.99")
		req.Header.Set("Forwarded", "for=192.0.2.98")
		for _, res := range []*Resolver{NewHeaderless(), NewAnonymous()} {
			if _, _, client := res.Resolve(req); client.String() != want {
				t.Errorf("%s: client = %s, want %s", peer, client, want)
			}
		}
	}
}

// Identity headers mean nothing, whoever sends them.
func TestIdentityHeadersIgnored(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "127.0.0.1:40000"
	req.Header.Set("Remote-User", "admin")
	req.Header.Set("Remote-Groups", "overfin-admins")
	if id, ok, _ := NewHeaderless().Resolve(req); ok || id.Subject != "" {
		t.Errorf("headerless: an identity from headers: %+v", id)
	}
	if id, ok, _ := NewAnonymous().Resolve(req); !ok || !id.Anonymous || id.Subject != "" {
		t.Errorf("anonymous: %+v, ok=%v", id, ok)
	}
}
