// Package private tells whether a request comes from a private address
// (the LAN, a VPN, the machine itself): the backend's own listener (the
// panel, SECURITY.md rule 129) and the bundled gateway's plain-http site
// (rule 119) answer no other. It imports nothing of Overfin's, so the
// gateway can use it.
package private

import (
	"net/http"
	"net/netip"
	"strings"
)

// Addr reports whether ip is private: loopback, link-local, the private
// IPv4 ranges, the shared range VPNs use (100.64.0.0/10), and unique-local
// IPv6.
func Addr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip)
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Request reports whether a request comes from a private address, and was
// relayed, if at all, for private addresses only: a proxy on the machine
// or the LAN, relaying for the internet, doesn't make the internet
// private.
func Request(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && Addr(peer.Addr()) && relayedPrivately(r.Header)
}

// relayedPrivately reports whether every address a proxy says it relayed
// for is private. Anything unreadable counts as public.
func relayedPrivately(h http.Header) bool {
	var addrs []string
	for _, v := range h.Values("X-Forwarded-For") {
		addrs = append(addrs, strings.Split(v, ",")...)
	}
	addrs = append(addrs, h.Values("X-Real-Ip")...)
	for _, v := range h.Values("Forwarded") {
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' }) {
			if k, val, ok := strings.Cut(strings.TrimSpace(part), "="); ok && strings.EqualFold(k, "for") {
				val = strings.Trim(val, `"`)
				if strings.HasPrefix(val, "[") {
					val, _, _ = strings.Cut(strings.TrimPrefix(val, "["), "]")
				} else if host, _, ok := strings.Cut(val, ":"); ok && strings.Count(val, ":") == 1 {
					val = host
				}
				addrs = append(addrs, val)
			}
		}
	}
	for _, a := range addrs {
		ip, err := netip.ParseAddr(strings.TrimSpace(a))
		if err != nil || !Addr(ip) {
			return false
		}
	}
	return true
}
