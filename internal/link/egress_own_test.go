package link

import (
	"net"
	"testing"
)

// Egress never reaches the gateway's own machine by one of its addresses
// (its LAN or public one, a container bridge's): only another machine's.
func TestEgressRefusesOwnAddresses(t *testing.T) {
	was := interfaceAddrs
	interfaceAddrs = func() ([]net.Addr, error) {
		_, n, _ := net.ParseCIDR("192.0.2.77/24")
		n.IP = net.ParseIP("192.0.2.77")
		return []net.Addr{n}, nil
	}
	t.Cleanup(func() { interfaceAddrs = was })
	if _, ok := egressTarget("192.0.2.77:443"); ok {
		t.Error("the gateway's own address reached")
	}
	if target, ok := egressTarget("192.0.2.78:443"); !ok || target != "192.0.2.78:443" {
		t.Errorf("another machine's: %q %v", target, ok)
	}
}
