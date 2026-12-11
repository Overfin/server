package admin

import (
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// ownHost reports whether a request names the panel by an address or a
// name an attacker can't point elsewhere: an IP address, localhost, or
// this machine's own name (bare or .local). A page on the LAN rebinding
// its own name to the server's address (DNS rebinding) passes the
// address and origin checks, its requests being same-origin from a
// private address; its Host gives it away. Over HTTPS the certificate's
// name already does: the browser refuses another.
func ownHost(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	name, err := os.Hostname()
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	if err != nil || name == "" {
		return false
	}
	short, _, _ := strings.Cut(name, ".")
	return host == name || host == short || host == short+".local" || slices.Contains(testHosts, host)
}

// testHosts are more names taken as the machine's, set by tests only
// (httptest's example.com).
var testHosts []string

// notOwnHost answers a request that named the panel otherwise.
func notOwnHost(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusMisdirectedRequest)
	w.Write([]byte("Open the control panel by this machine's address (http://<its LAN address>:8081), " +
		"its name, or localhost: other names aren't answered, so that no web page can reach it by its own.\n"))
}
