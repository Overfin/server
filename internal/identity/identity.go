// Package identity carries who is making each request, and from where
// (SECURITY.md rules 19, 20 and 22).
//
// No identity ever comes from a request's headers: Overfin's own login sets
// it (With), from its cookie. The client's address is the connection's,
// which the link sets to the visitor's as the gateway gives it; no
// forwarded header is read.
package identity

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Identity is who the visitor is.
type Identity struct {
	// Subject is the stable user ID from the identity provider. Empty for
	// anonymous visitors.
	Subject string
	// Groups the user belongs to, as the identity provider reports them.
	Groups []string
	// Anonymous is true in anonymous mode.
	Anonymous bool
}

// Limits on identity values. Real values are far smaller.
const (
	maxSubjectLen = 256
	maxGroups     = 100
	maxGroupLen   = 128
)

// Resolver turns a request into an identity and a client IP.
type Resolver struct {
	anonymous bool
}

// NewHeaderless returns a Resolver that takes no identity from the request
// at all: with Overfin's own login, identity comes from the login cookie.
func NewHeaderless() *Resolver { return &Resolver{} }

// NewAnonymous gives every visitor the anonymous identity.
func NewAnonymous() *Resolver { return &Resolver{anonymous: true} }

// Resolve returns the request's identity (ok is false when there is none) and
// the client's IP address: the connection's.
func (r *Resolver) Resolve(req *http.Request) (id Identity, ok bool, client netip.Addr) {
	client = peerAddr(req)
	if r.anonymous {
		return Identity{Anonymous: true}, true, client
	}
	return Identity{}, false, client
}

// peerAddr is the address of whoever opened the connection.
func peerAddr(req *http.Request) netip.Addr {
	ap, err := netip.ParseAddrPort(req.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	// An IPv4 address seen through an IPv6 socket looks like ::ffff:1.2.3.4.
	return ap.Addr().Unmap()
}

// validGroup accepts printable text up to maxGroupLen bytes: letters in any
// language, digits, spaces and punctuation, but no control characters and no
// invalid UTF-8.
func validGroup(g string) bool {
	if g == "" || len(g) > maxGroupLen || !utf8.ValidString(g) {
		return false
	}
	for _, r := range g {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// validValue accepts non-empty printable ASCII up to max bytes. Identity
// values end up in logs and databases; nothing exotic is allowed in.
func validValue(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// ---- Request context --------------------------------------------------------

// ctxKey is unexported, so no other package can read or overwrite the values.
type ctxKey int

const (
	identityKey ctxKey = iota
	clientKey
)

// FromContext returns the identity attached by Middleware.
// With returns ctx carrying id, for identity sources other than headers.
func With(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey, id)
}

// CleanGroups keeps the valid group names among names, at most maxGroups.
func CleanGroups(names []string) []string {
	out := []string{}
	for _, g := range names {
		if g = strings.TrimSpace(g); validGroup(g) && len(out) < maxGroups {
			out = append(out, g)
		}
	}
	return out
}

// ValidSubject reports whether s can be a user ID.
func ValidSubject(s string) bool { return validValue(s, maxSubjectLen) }

func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey).(Identity)
	return id, ok
}

// ClientIP returns the client address attached by Middleware.
func ClientIP(ctx context.Context) netip.Addr {
	addr, _ := ctx.Value(clientKey).(netip.Addr)
	return addr
}

// Middleware resolves every request once and attaches the result to its
// context. It refuses nothing by itself; Require does that.
func (r *Resolver) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id, ok, client := r.Resolve(req)
		ctx := context.WithValue(req.Context(), clientKey, client)
		if ok {
			ctx = context.WithValue(ctx, identityKey, id)
		}
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}
