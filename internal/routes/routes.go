// Package routes is how Overfin's parts declare their routes.
//
// A part never gets the raw HTTP mux. It gets a Registrar, which only
// accepts fixed routes under /api/v1/. Catch-all patterns are refused, so no
// part can turn the server into a passthrough proxy.
//
// Routes are protected by default: Handle wraps every route in the
// registrar's protection (the identity check). Only HandlePublic skips it,
// so forgetting a check isn't possible.
package routes

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Set is the routes of one part of Overfin, such as library browsing or
// playback.
type Set interface {
	// Name is a short, unique identifier, like "library".
	Name() string
	// Register declares every route the part serves.
	Register(r *Registrar) error
}

// Registrar collects the routes the sets declare.
type Registrar struct {
	mux     *http.ServeMux
	protect func(http.Handler) http.Handler
	owner   string
	routes  map[string]string // pattern -> the set that registered it
	public  map[string]bool   // patterns registered with HandlePublic
	nav     map[string]bool   // paths registered with HandleNavigation
	codes   map[string]bool   // their prefixes, for those ending in a code
	cross   map[string]bool   // paths registered with HandleCrossSite, or allowed with AllowCrossSite
	media   []string          // path prefixes registered with HandleMedia
	// Slow, when set, is told of every request a route took longer than
	// SlowAfter to answer, by its pattern (streams aside: they last), with
	// the request's note (Note).
	Slow      func(pattern string, took time.Duration, note string)
	SlowAfter time.Duration
}

// NewRegistrar returns a Registrar that adds routes to mux, wrapping every
// non-public route with protect.
func NewRegistrar(mux *http.ServeMux, protect func(http.Handler) http.Handler) *Registrar {
	return &Registrar{mux: mux, protect: protect, routes: make(map[string]string),
		public: make(map[string]bool), nav: make(map[string]bool), codes: make(map[string]bool), cross: make(map[string]bool)}
}

// Load registers each set's routes, stopping at the first error.
func (r *Registrar) Load(sets ...Set) error {
	for _, p := range sets {
		r.owner = p.Name()
		if err := p.Register(r); err != nil {
			return fmt.Errorf("routes %s: %w", p.Name(), err)
		}
	}
	r.owner = ""
	return nil
}

// Handle adds one protected route. The pattern must be "METHOD /api/v1/...",
// using Go's ServeMux syntax, for example "GET /api/v1/titles/{titleId}".
func (r *Registrar) Handle(pattern string, h http.Handler) error {
	return r.add(pattern, r.protect(h), false)
}

// HandlePublic adds a route that needs no identity. Public routes must never
// reveal anything about users, upstream servers or software versions
// (SECURITY.md rule 55).
func (r *Registrar) HandlePublic(pattern string, h http.Handler) error {
	return r.add(pattern, h, true)
}

// HandleNavigation adds a public GET route that another site may send the
// browser to, such as an identity provider returning from a login, or an
// email's link. Every other route refuses cross-site requests. The path
// must be fixed, but may end in one code ("/api/v1/invite/{code}"), and
// the handler must not act on anything but that code and its own query.
func (r *Registrar) HandleNavigation(pattern string, h http.Handler) error {
	method, path, _ := strings.Cut(pattern, " ")
	prefix, last := path, ""
	if i := strings.LastIndex(path, "/"); i >= 0 {
		prefix, last = path[:i+1], path[i+1:]
	}
	coded := strings.HasPrefix(last, "{") && strings.HasSuffix(last, "}") && !strings.Contains(last, "...")
	if method != http.MethodGet || strings.Contains(prefix, "{") || (strings.Contains(last, "{") && !coded) {
		return fmt.Errorf("route %q: navigation routes must be GET with a fixed path, ending in a code at most", pattern)
	}
	// A code right under the API's root would let every one-word API
	// route be reached from another site.
	if coded && prefix == "/api/v1/" {
		return fmt.Errorf("route %q: a navigation route's code comes after a fixed word", pattern)
	}
	if err := r.add(pattern, h, true); err != nil {
		return err
	}
	if coded {
		r.codes[prefix] = true
	} else {
		r.nav[path] = true
	}
	return nil
}

// HandlePage adds one of Overfin's own pages at the site's root, such as
// "GET /signin" or "GET /invite/{code}": public, GET only, one plain word
// and at most a code after it, served before the site's own pages. People
// arrive there from elsewhere, so it's a navigation route.
func (r *Registrar) HandlePage(pattern string, h http.Handler) error {
	method, path, _ := strings.Cut(pattern, " ")
	if method != http.MethodGet || !pagePattern.MatchString(path) {
		return fmt.Errorf("route %q: pages are GET, one word at the root, and a code at most", pattern)
	}
	if prev, ok := r.routes[pattern]; ok {
		return fmt.Errorf("route %q already registered by %s", pattern, prev)
	}
	if err := handle(r.mux, pattern, h); err != nil {
		return err
	}
	r.routes[pattern] = r.owner
	r.public[pattern] = true
	if prefix, coded := strings.CutSuffix(path, "/{code}"); coded {
		r.codes[prefix+"/"] = true
	} else {
		r.nav[path] = true
	}
	return nil
}

// pagePattern is a page's path: /word, or /word/{code}.
var pagePattern = regexp.MustCompile(`^/[a-z]{2,16}(/\{code\})?$`)

// HandleCrossSite adds a public GET route that accepts any request, from
// any site: the gate a reverse proxy consults before serving the site's
// pages, which must answer only whether the visitor is logged in, and the
// server's info and brand, which are public.
func (r *Registrar) HandleCrossSite(pattern string, h http.Handler) error {
	method, path, _ := strings.Cut(pattern, " ")
	if method != http.MethodGet || strings.Contains(path, "{") {
		return fmt.Errorf("route %q: cross-site routes must be GET with a fixed path", pattern)
	}
	if err := r.add(pattern, h, true); err != nil {
		return err
	}
	r.cross[path] = true
	return nil
}

// AllowCrossSite lets any site GET one fixed path of a public route already
// added, as HandleCrossSite's: the logo, among the branding files.
func (r *Registrar) AllowCrossSite(path string) error {
	if strings.Contains(path, "{") || !r.publicGET(path) {
		return fmt.Errorf("path %q: only a fixed path of a public GET route may be cross-site", path)
	}
	r.cross[path] = true
	return nil
}

// publicGET reports whether a GET of path reaches a public route.
func (r *Registrar) publicGET(path string) bool {
	_, pattern := r.mux.Handler(&http.Request{Method: http.MethodGet, URL: &url.URL{Path: path}, Host: "x"})
	return strings.HasPrefix(pattern, "GET ") && r.public[pattern]
}

// HandleMedia adds a public GET route for media, which another site may
// fetch: a paired server's site playing this server's streams. The handler
// checks every request itself (its ticket says whose it is and which site
// may fetch it); this server's own session cookies are SameSite=Strict, so
// a request from another site never carries one.
func (r *Registrar) HandleMedia(pattern string, h http.Handler) error {
	method, path, _ := strings.Cut(pattern, " ")
	prefix, _, _ := strings.Cut(path, "{")
	if method != http.MethodGet || !strings.HasPrefix(prefix, "/api/v1/") || !strings.HasSuffix(prefix, "/") {
		return fmt.Errorf("route %q: media routes must be GET, under /api/v1/", pattern)
	}
	if err := r.add(pattern, h, true); err != nil {
		return err
	}
	r.media = append(r.media, prefix)
	return nil
}

// IsCrossSite reports whether a request path belongs to a cross-site route
// (the gate, the server's info, brand and logo, or media).
func (r *Registrar) IsCrossSite(path string) bool {
	for _, p := range r.media {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return r.cross[path]
}

// IsNavigation reports whether a request path belongs to a navigation route.
func (r *Registrar) IsNavigation(path string) bool {
	if r.nav[path] {
		return true
	}
	i := strings.LastIndex(path, "/")
	return i >= 0 && i < len(path)-1 && r.codes[path[:i+1]]
}

func (r *Registrar) add(pattern string, h http.Handler, public bool) error {
	if err := checkPattern(pattern); err != nil {
		return err
	}
	if prev, ok := r.routes[pattern]; ok {
		return fmt.Errorf("route %q already registered by %s", pattern, prev)
	}
	if err := handle(r.mux, pattern, r.timed(pattern, h)); err != nil {
		return err
	}
	r.routes[pattern] = r.owner
	r.public[pattern] = public
	return nil
}

// handle adds a route to mux, a pattern overlapping another's an error
// (ServeMux panics on one): a part whose routes depend on a setting is
// set up again on each change, never taking the server down.
func handle(mux *http.ServeMux, pattern string, h http.Handler) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("route %q: %v", pattern, p)
		}
	}()
	mux.Handle(pattern, h)
	return nil
}

// timed tells Slow of the requests h answers slowly.
func (r *Registrar) timed(pattern string, h http.Handler) http.Handler {
	if r.Slow == nil || strings.Contains(pattern, "/stream/") {
		return h
	}
	slow, after := r.Slow, r.SlowAfter
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		start := time.Now()
		var note string
		h.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), noteKey{}, &note)))
		if took := time.Since(start); took > after {
			slow(pattern, took, note)
		}
	})
}

type noteKey struct{}

// Note says, for a request's slow log, what its answer took: a few fixed
// words (where an image came from, say), never who asked or for what
// (SECURITY.md rule 54). The last one said is logged.
func Note(ctx context.Context, note string) {
	if n, ok := ctx.Value(noteKey{}).(*string); ok {
		*n = note
	}
}

// IsPublic reports whether pattern was registered with HandlePublic.
func (r *Registrar) IsPublic(pattern string) bool {
	return r.public[pattern]
}

// HandleFunc is Handle for plain functions.
func (r *Registrar) HandleFunc(pattern string, f func(http.ResponseWriter, *http.Request)) error {
	return r.Handle(pattern, http.HandlerFunc(f))
}

// Routes returns every registered pattern and the set that owns it.
func (r *Registrar) Routes() map[string]string {
	out := make(map[string]string, len(r.routes))
	for k, v := range r.routes {
		out[k] = v
	}
	return out
}

var allowedMethods = map[string]bool{
	http.MethodGet:    true,
	http.MethodPost:   true,
	http.MethodPut:    true,
	http.MethodPatch:  true,
	http.MethodDelete: true,
}

func checkPattern(pattern string) error {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || !allowedMethods[method] {
		return fmt.Errorf("route %q: must start with GET, POST, PUT, PATCH or DELETE", pattern)
	}
	if !strings.HasPrefix(path, "/api/v1/") {
		return fmt.Errorf("route %q: path must start with /api/v1/", pattern)
	}
	if strings.HasSuffix(path, "/") {
		// In ServeMux, a trailing slash matches every path below it.
		return fmt.Errorf("route %q: trailing slash would match a whole subtree", pattern)
	}
	if strings.Contains(path, "...}") {
		// "{rest...}" captures the rest of the path: a passthrough in disguise.
		return fmt.Errorf("route %q: catch-all wildcards are not allowed", pattern)
	}
	return nil
}
