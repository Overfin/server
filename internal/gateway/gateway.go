// Package gateway is Overfin's gateway: the only part the internet
// reaches. It passes on, over the link its backend opened (internal/link),
// exactly the routes the API specification lists (the allowlist: api
// package) and the site's pages, with the visitor's address; everything
// else is refused at the gateway. It holds nothing personal: no data, no
// secret of Overfin's, nothing about visitors in its logs (SECURITY.md,
// the gateway).
package gateway

import (
	"crypto/ed25519"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/overfin/server/api"
	"github.com/overfin/server/internal/edge"
	"github.com/overfin/server/internal/link"
)

// Backend is the gateway's side of the link, as the gateway uses it.
type Backend interface {
	http.RoundTripper
	Status() link.Status
	// BackendKey checks the backend's edge signatures (package edge).
	BackendKey() ed25519.PublicKey
}

// Handler passes visitors' requests to the backend: the API's routes the
// specification lists, and GET for the site's pages; every other request
// gets a plain 404 here, without reaching the backend. Beside its backend
// (a Socket), requests needing a session go on unchecked: the backend
// checks them, and its gateway has no key to check them with.
func Handler(b Backend, version string, revoked *Revocations, cache *Cache, logger *slog.Logger) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "backend"
			pr.Out.Host = pr.In.Host
			// Only the gateway says who the visitor is: whatever a visitor
			// sent in its name is dropped.
			pr.Out.Header.Del("X-Forwarded-For")
			pr.Out.Header.Del("X-Forwarded-Host")
			pr.Out.Header.Del("X-Forwarded-Proto")
			pr.Out.Header.Del("Forwarded")
			pr.Out.Header.Del("X-Real-Ip")
			// Nothing upgrades through the link (HTTP/2 has no upgrades).
			pr.Out.Header.Del("Upgrade")
			pr.Out.Header.Del("Connection")
			pr.Out.Header.Set(link.ClientAddr, ClientAddr(pr.In))
			if Proxied(pr.In) {
				pr.Out.Header.Set(link.Proxied, "1")
			}
			// HTTPS: the gateway's own, or a trusted proxy's in front of it
			// (it makes the backend's cookies stricter, never looser).
			if pr.In.TLS != nil || viaTrustedHTTPS(pr.In) {
				pr.Out.Header.Set("X-Forwarded-Proto", "https")
			}
		},
		Transport:     b,
		FlushInterval: -1, // streams pass as they come
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, link.ErrNoBackend) {
				down(w, r, b.Status(), version)
				return
			}
			if r.Context().Err() != nil {
				return // the visitor left
			}
			logger.Warn("gateway: the backend didn't answer a request", "err", err)
			down(w, r, b.Status(), version)
		},
	}
	_, beside := b.(*Socket)
	// Every way to the backend goes through the streams' shares.
	toBackend := newStreams().Wrap(proxy)
	mux := http.NewServeMux()
	for _, op := range api.Operations() {
		if op.Planned {
			continue
		}
		var h http.Handler = wholeBody(toBackend)
		if cache != nil && strings.HasPrefix(op.Path, "/api/v1/images/") {
			h = cache.Wrap(toBackend)
		}
		if !op.Public && !beside {
			h = requireSession(b, revoked, h)
		}
		mux.Handle(op.Method+" "+op.Path, h)
	}
	// The site's pages: GET (and HEAD) only, never the control panel, the
	// apps' API, nor an API route the specification doesn't list.
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if refused(r.URL.Path) {
			notFound(w)
			return
		}
		toBackend.ServeHTTP(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { notFound(w) })
	return progressWrites(stripInternal(withClientAddr(Limit(canonical(mux)))))
}

// cleanQuery says whether a query parses whole: the proxy would drop
// what doesn't ("?;", "?%zz"), and the backend then see none, so a route
// refusing any query (a paired server's stream, MSFP media section 2)
// would take it.
func cleanQuery(raw string) bool {
	_, err := url.ParseQuery(raw)
	return err == nil
}

// canonical lets through only a path written one way: no encoded slash
// or backslash, no backslash, no empty or dot segment, no control
// character. The gateway's routes and refusals, and the backend's, then
// read the same path; any other spelling gets a plain 404 here.
func canonical(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The API's routes read their queries: one that doesn't parse is
		// refused there; a site page's (a pasted "?q=100%") goes on, as
		// the proxy drops what doesn't parse.
		if !canonicalPath(r.URL.Path, r.URL.EscapedPath()) || strings.HasPrefix(r.URL.Path, "/api/") && !cleanQuery(r.URL.RawQuery) {
			notFound(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func canonicalPath(p, escaped string) bool {
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "//") || strings.Contains(p, `\`) {
		return false
	}
	if e := strings.ToLower(escaped); strings.Contains(e, "%2f") || strings.Contains(e, "%5c") {
		return false
	}
	for _, c := range []byte(p) {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// stripInternal takes off what only the gateway itself may send the
// backend: its cache's check (link.CheckOnly), the visitor's address, and
// the way it came (link.Proxied).
func stripInternal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(link.CheckOnly)
		r.Header.Del(link.ClientAddr)
		r.Header.Del(link.Proxied)
		next.ServeHTTP(w, r)
	})
}

// requireSession lets through only a request that carries a login cookie
// and the backend's signature of it (package edge): without one, the
// visitor isn't signed in, and the backend isn't asked. A filter only: the
// backend checks the session itself.
func requireSession(b Backend, revoked *Revocations, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, token, ok := edge.Pair(r)
		key := b.BackendKey()
		if !ok || key == nil || !edge.Verify(key, login, token) || revoked.Revoked(login) {
			lockDown(w)
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"not-authenticated","title":"Not logged in","status":401}` + "\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refused are the paths the gateway never passes on as pages. The link
// between servers lives under /link/; /link alone is the page where a
// signed-in person confirms a screen's code, a page like the others.
func refused(p string) bool {
	if strings.HasPrefix(p, "/link/") {
		return true
	}
	for _, prefix := range []string{"/api/", "/admin", "/apps"} {
		if p == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// lockDown sets the headers the backend puts on everything it answers
// (server.securityHeaders), on an answer of the gateway's own.
func lockDown(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

func notFound(w http.ResponseWriter) {
	// The backend's own 404, byte for byte, headers too: a path refused
	// here can't be told from one the backend refused, a federation call
	// whose signature failed among them (MSFP core sections 3 and 14,
	// "Probing").
	lockDown(w)
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(notFoundBody))
}

// notFoundBody is problem.Send's not-found body.
const notFoundBody = `{"type":"not-found","title":"Not found","status":404}` + "\n"
