// Package identitytest is for tests only: a request's identity from the
// headers Remote-User and Remote-Groups ("|" between groups), believed from
// loopback only, so tests can be anyone without a sign-in. Overfin itself
// never takes an identity from a request's headers.
package identitytest

import (
	"net/http"
	"net/netip"
	"strings"

	"github.com/overfin/server/internal/identity"
)

// ClientAddr makes the address the header Test-Client-Addr names the
// request's own, when it comes from loopback, as the link does with the
// address its gateway gives: tests can then come from anywhere.
func ClientAddr(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if addr, perr := netip.ParseAddr(r.Header.Get("Test-Client-Addr")); err == nil && perr == nil && peer.Addr().IsLoopback() {
			r.RemoteAddr = netip.AddrPortFrom(addr, 1).String()
		}
		r.Header.Del("Test-Client-Addr")
		next.ServeHTTP(w, r)
	})
}

// Middleware sets the identity the headers name, when the request comes
// from loopback, and the client's address as identity's own middleware
// does.
func Middleware(next http.Handler) http.Handler {
	return identity.NewHeaderless().Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := r.Header.Get("Remote-User")
		if identity.ClientIP(r.Context()).IsLoopback() && identity.ValidSubject(user) {
			var groups []string
			if g := r.Header.Get("Remote-Groups"); g != "" {
				groups = identity.CleanGroups(strings.Split(g, "|"))
			}
			r = r.WithContext(identity.With(r.Context(), identity.Identity{Subject: user, Groups: groups}))
		}
		next.ServeHTTP(w, r)
	}))
}
