// Package cookie sets and reads Overfin's cookies, the same way everywhere.
//
// Over HTTPS, a cookie gets the __Host- prefix and the Secure flag, so no
// other subdomain can set it and it never travels unencrypted (SECURITY.md
// rule 26). Over plain http, which an operator may choose for a LAN or a
// test, browsers refuse both, so the cookie goes without them. A cookie set
// one way is never read the other way: a plain-http cookie can't stand in
// for an HTTPS one.
//
// Every cookie is HttpOnly, for the whole site (Path=/), and SameSite=Strict
// unless the caller asks for Lax.
package cookie

import (
	"context"
	"net/http"
	"strings"
	"sync"
)

type ctxKey struct{}

// AlwaysSecure marks every request as HTTPS, for a site whose public
// address is https:// even if its proxy doesn't say so.
func AlwaysSecure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, true)))
	})
}

// Secure reports whether the request came over HTTPS: on a TLS connection,
// through a proxy that says so (X-Forwarded-Proto; several proxies' in
// order, the visitor's first: "https, http"), or on a site marked
// AlwaysSecure. Anyone can claim the header; it only ever makes cookies
// stricter.
func Secure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if always, _ := r.Context().Value(ctxKey{}).(bool); always {
		return true
	}
	first, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(first), "https")
}

// Name is the cookie's name for this request: base, with the __Host- prefix
// over HTTPS.
func Name(r *http.Request, base string) string {
	if Secure(r) {
		return "__Host-" + base
	}
	return base
}

// Set sets c, whose Name is the base name, as this request's scheme allows.
func Set(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
	out := *c
	out.Name = Name(r, c.Name)
	out.Path = "/"
	out.Domain = ""
	out.Secure = Secure(r)
	out.HttpOnly = true
	if out.SameSite != http.SameSiteLaxMode {
		out.SameSite = http.SameSiteStrictMode
	}
	http.SetCookie(w, &out)
	if j := jarOf(r); j != nil {
		j.mu.Lock()
		if _, ok := j.set[out.Name]; !ok {
			j.order = append(j.order, out.Name)
		}
		j.set[out.Name] = &out
		j.mu.Unlock()
	}
}

// Get reads the cookie with this base name, as set over this request's
// scheme: in a request answered in parts (Shared), as an earlier part set
// it, if one did.
func Get(r *http.Request, base string) (*http.Cookie, error) {
	name := Name(r, base)
	if j := jarOf(r); j != nil {
		j.mu.Lock()
		c := j.set[name]
		j.mu.Unlock()
		if c != nil {
			if c.MaxAge < 0 || c.Value == "" {
				return nil, http.ErrNoCookie
			}
			return &http.Cookie{Name: c.Name, Value: c.Value}, nil
		}
	}
	return r.Cookie(name)
}

// A jar holds the cookies the parts of one request set (a batch's
// requests, run side by side as the caller): each part sees those set
// before it, as a browser would between requests, and the request answers
// with them all, a part that failed included.
type jar struct {
	hold  sync.Mutex // Hold's
	mu    sync.Mutex // set's and order's
	set   map[string]*http.Cookie
	order []string
}

type jarKey struct{}

func jarOf(r *http.Request) *jar {
	j, _ := r.Context().Value(jarKey{}).(*jar)
	return j
}

// Shared gives ctx a jar for a request answered in parts: requests made
// with it share the cookies they set (Set, Get, Hold, Kept).
func Shared(ctx context.Context) context.Context {
	return context.WithValue(ctx, jarKey{}, &jar{set: map[string]*http.Cookie{}})
}

// Hold lets one part of a request at a time read a cookie and set it, so
// two parts finding none don't each make one (a session, say): release it
// once set. Outside a Shared request it holds nothing.
func Hold(r *http.Request) (release func()) {
	j := jarOf(r)
	if j == nil {
		return func() {}
	}
	j.hold.Lock()
	return j.hold.Unlock
}

// Kept is what a Shared request's parts set, each cookie as last set, in
// the order first set: Set-Cookie values.
func Kept(ctx context.Context) []string {
	j, _ := ctx.Value(jarKey{}).(*jar)
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, 0, len(j.order))
	for _, name := range j.order {
		if v := j.set[name].String(); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Clear removes the cookie with this base name.
func Clear(w http.ResponseWriter, r *http.Request, base string) {
	Set(w, r, &http.Cookie{Name: base, Value: "", MaxAge: -1})
}
