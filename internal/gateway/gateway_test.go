package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/edge"
	"github.com/overfin/server/internal/link"
	"github.com/overfin/server/internal/problem"
)

// fakeBackend answers with the path and the visitor's address it got.
type fakeBackend struct {
	connected bool
	mismatch  string
	seen      []string
	pub       ed25519.PublicKey
}

func (f *fakeBackend) BackendKey() ed25519.PublicKey { return f.pub }

func (f *fakeBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	if !f.connected {
		return nil, link.ErrNoBackend
	}
	f.seen = append(f.seen, r.Method+" "+r.URL.Path)
	body := r.URL.Path + " from " + r.Header.Get(link.ClientAddr) + " xff=" + r.Header.Get("X-Forwarded-For") +
		" proto=" + r.Header.Get("X-Forwarded-Proto") + " host=" + r.Host
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (f *fakeBackend) Status() link.Status {
	return link.Status{Connected: f.connected, Mismatch: f.mismatch}
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func do(h http.Handler, method, path, from string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = from
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAllowlist(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	b := &fakeBackend{connected: true, pub: pub}
	h := Handler(b, "1.0", nil, nil, quiet)
	signedIn := "overfin-login=L; overfin-edge=" + edge.Sign(key, "L")
	for _, c := range []struct {
		method, path string
		passes       bool
	}{
		{"GET", "/api/v1/health", true},
		{"POST", "/api/v1/signin", true},
		{"GET", "/api/v1/titles/abc123", true},
		{"GET", "/api/v1/stream/tk/segment-3.ts", true},
		{"POST", "/api/v1/federation/titles", true},
		{"GET", "/", true},
		{"GET", "/title/m550988/free-guy", true},
		{"GET", "/signin", true},
		{"GET", "/link", true}, // confirming a screen's code
		{"HEAD", "/", true},
		// Never through the gateway.
		{"GET", "/admin/", false},
		{"GET", "/admin/api/session", false},
		{"POST", "/admin/login", false},
		{"GET", "/apps/v1/titles", false},
		{"GET", "/link/v1/status", false},
		{"GET", "/api/v1/not-a-route", false},
		{"DELETE", "/api/v1/health", false},
		{"POST", "/title/m550988/free-guy", false},
		{"PUT", "/", false},
	} {
		b.seen = nil
		rec := do(h, c.method, c.path, "203.0.113.5:4000", "Cookie", signedIn)
		if passed := len(b.seen) == 1; passed != c.passes {
			t.Errorf("%s %s: passed %v (%d)", c.method, c.path, passed, rec.Code)
		}
		if !c.passes && rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s refused with %d", c.method, c.path, rec.Code)
		}
	}
}

func TestClientAddress(t *testing.T) {
	b := &fakeBackend{connected: true}
	h := Handler(b, "1.0", nil, nil, quiet)

	// A visitor naming someone else: ignored.
	rec := do(h, "GET", "/", "203.0.113.5:4000", "X-Forwarded-For", "198.51.100.9", "X-Real-Ip", "198.51.100.9")
	if got := rec.Body.String(); !strings.Contains(got, "from 203.0.113.5:4000") || strings.Contains(got, "198.51.100.9") {
		t.Errorf("spoofed: %s", got)
	}

	// Behind a trusted HTTP proxy: the last untrusted hop.
	HTTPProxies = []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}
	t.Cleanup(func() { HTTPProxies = nil })
	rec = do(h, "GET", "/", "10.20.0.2:5000", "X-Forwarded-For", "198.51.100.1, 192.0.2.44, 10.20.0.3")
	if got := rec.Body.String(); !strings.Contains(got, "from 192.0.2.44:0") {
		t.Errorf("behind a proxy: %s", got)
	}
	// A proxy adding its own line after the visitor's: its line counts.
	rec = do(h, "GET", "/", "10.20.0.2:5000", "X-Forwarded-For", "198.51.100.9", "X-Forwarded-For", "192.0.2.45")
	if got := rec.Body.String(); !strings.Contains(got, "from 192.0.2.45:0") {
		t.Errorf("two lines: %s", got)
	}
	// HTTPS a trusted proxy took the request over: said to the backend,
	// with the visitor's host; a visitor saying it is ignored.
	rec = do(h, "GET", "/", "10.20.0.2:5000", "X-Forwarded-For", "192.0.2.45", "X-Forwarded-Proto", "https")
	if got := rec.Body.String(); !strings.Contains(got, "proto=https") || !strings.Contains(got, "host=example.com") {
		t.Errorf("through a proxy over HTTPS: %s", got)
	}
	rec = do(h, "GET", "/", "203.0.113.5:4000", "X-Forwarded-Proto", "https")
	if got := rec.Body.String(); strings.Contains(got, "proto=https") {
		t.Errorf("a visitor's claim: %s", got)
	}
}

func TestDownPages(t *testing.T) {
	b := &fakeBackend{}
	h := Handler(b, "1.0", nil, nil, quiet)
	rec := do(h, "GET", "/", "203.0.113.5:4000", "Accept-Language", "fr-CA,fr;q=0.9")
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "Hors d’atteinte") || rec.Header().Get("Retry-After") == "" {
		t.Errorf("unreachable, French: %d %s", rec.Code, rec.Body.String())
	}
	b.mismatch = "0.9"
	rec = do(h, "GET", "/api/v1/health", "203.0.113.5:4000")
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "server-updating") {
		t.Errorf("updating, API: %d %s", rec.Code, rec.Body.String())
	}
	for _, word := range []string{"backend", "media server"} {
		if strings.Contains(do(h, "GET", "/", "203.0.113.5:1").Body.String(), word) {
			t.Errorf("the page names %q", word)
		}
	}
}

func TestProxyHeaders(t *testing.T) {
	// Version 1, then the connection's own bytes untouched.
	r := bytes.NewReader([]byte("PROXY TCP4 198.51.100.7 192.0.2.10 51000 443\r\nHELLO"))
	a, err := readProxyHeader(r)
	if err != nil || a.String() != "198.51.100.7:51000" {
		t.Fatalf("v1: %v %v", a, err)
	}
	if rest, _ := io.ReadAll(r); string(rest) != "HELLO" {
		t.Errorf("v1 read too much: %q", rest)
	}
	// Version 2, IPv6.
	var h bytes.Buffer
	h.Write(v2Signature)
	h.Write([]byte{0x21, 0x21})
	binary.Write(&h, binary.BigEndian, uint16(36))
	src := netip.MustParseAddr("2001:db8::7").As16()
	h.Write(src[:])
	h.Write(make([]byte, 16))
	binary.Write(&h, binary.BigEndian, uint16(4433))
	binary.Write(&h, binary.BigEndian, uint16(443))
	h.WriteString("TLS")
	r = bytes.NewReader(h.Bytes())
	a, err = readProxyHeader(r)
	if err != nil || a.String() != "[2001:db8::7]:4433" {
		t.Fatalf("v2: %v %v", a, err)
	}
	if rest, _ := io.ReadAll(r); string(rest) != "TLS" {
		t.Errorf("v2 read too much: %q", rest)
	}
	if _, err := readProxyHeader(strings.NewReader("GET / HTTP/1.1\r\n")); err == nil {
		t.Error("no header accepted")
	}
}

// The listener reads the header only from the proxies named.
func TestProxyListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pl := &ProxyListener{Listener: ln, From: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	go func() {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err == nil {
			c.Write([]byte("PROXY TCP4 198.51.100.7 192.0.2.10 51000 443\r\nX"))
			c.Close()
		}
	}()
	c, err := pl.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.RemoteAddr().String() != "198.51.100.7:51000" {
		t.Errorf("remote %s", c.RemoteAddr())
	}
	pl.Close()
}

// A proxy's connection that never sends its header holds up only itself:
// the next connection is accepted, and its visitor read, at once.
func TestProxyListenerSilentConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pl := &ProxyListener{Listener: ln, From: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	defer pl.Close()
	silent, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	first, err := pl.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	go first.RemoteAddr() // its own goroutine waits for the header, as net/http's would

	start := time.Now()
	go func() {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err == nil {
			c.Write([]byte("PROXY TCP4 198.51.100.8 192.0.2.10 51001 443\r\n"))
			time.Sleep(time.Second)
			c.Close()
		}
	}()
	second, err := pl.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if got := second.RemoteAddr().String(); got != "198.51.100.8:51001" {
		t.Errorf("remote %s", got)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the second connection waited %s behind the silent one", took)
	}
}

// A proxy's connection with no header is closed: reading it fails.
func TestProxyListenerNoHeader(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pl := &ProxyListener{Listener: ln, From: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	defer pl.Close()
	go func() {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err == nil {
			c.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
			time.Sleep(time.Second)
			c.Close()
		}
	}()
	c, err := pl.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Read(make([]byte, 16)); err == nil {
		t.Error("a connection without its header was read")
	}
}

func TestLimits(t *testing.T) {
	now := time.Unix(1000, 0)
	l := &limiter{now: func() time.Time { return now }}
	a, other := netip.MustParseAddr("203.0.113.5"), netip.MustParseAddr("203.0.113.6")
	for i := 0; i < Burst; i++ {
		if !l.allow(a) {
			t.Fatalf("refused at %d", i)
		}
	}
	if l.allow(a) {
		t.Error("past the burst, allowed")
	}
	if !l.allow(other) {
		t.Error("another address refused")
	}
	now = now.Add(time.Second)
	for i := 0; i < Rate; i++ {
		if !l.allow(a) {
			t.Fatalf("a second later, refused at %d", i)
		}
	}
	if l.allow(a) {
		t.Error("past a second's refill, allowed")
	}
}

// Routes that need a session: refused at the gateway without the
// backend's signature of the login cookie; public routes don't need it.
func TestSessionFilter(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	b := &fakeBackend{connected: true, pub: pub}
	h := Handler(b, "1.0", nil, nil, quiet)
	for name, c := range map[string]struct {
		cookie string
		passes bool
	}{
		"nothing":               {"", false},
		"a login alone":         {"overfin-login=L", false},
		"a forged signature":    {"overfin-login=L; overfin-edge=" + edge.Sign(otherKey, "L"), false},
		"another login's":       {"overfin-login=M; overfin-edge=" + edge.Sign(key, "L"), false},
		"the real pair":         {"overfin-login=L; overfin-edge=" + edge.Sign(key, "L"), true},
		"the real pair, secure": {"__Host-overfin-login=L; __Host-overfin-edge=" + edge.Sign(key, "L"), true},
	} {
		b.seen = nil
		rec := do(h, "GET", "/api/v1/me", "203.0.113.5:1", "Cookie", c.cookie)
		if passed := len(b.seen) == 1; passed != c.passes {
			t.Errorf("%s: passed %v (%d)", name, passed, rec.Code)
		}
		if !c.passes && rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	// Public routes and pages pass without one.
	for _, path := range []string{"/api/v1/health", "/signin", "/"} {
		b.seen = nil
		do(h, "GET", path, "203.0.113.5:1")
		if len(b.seen) != 1 {
			t.Errorf("%s without a session: refused", path)
		}
	}
	b.seen = nil
	do(h, "POST", "/api/v1/federation/titles", "203.0.113.5:1")
	if len(b.seen) != 1 {
		t.Error("a paired server's request (signed, no session) refused")
	}
}

// eventsBackend streams one revocation, then answers the rest as fakeBackend.
type eventsBackend struct {
	fakeBackend
	revoke string
	access bool // send an access event too
}

func (e *eventsBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/link/v1/events" {
		sum := sha256.Sum256([]byte(e.revoke))
		line := `{"type":"revoked","seq":7,"hash":"` + hex.EncodeToString(sum[:]) + `","expires":` + strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + "}\n"
		if e.access {
			line += `{"type":"access"}` + "\n"
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(line)), Request: r}, nil
	}
	return e.fakeBackend.RoundTrip(r)
}

func TestRevocations(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	b := &eventsBackend{fakeBackend: fakeBackend{connected: true, pub: pub}, revoke: "ended"}
	rv := &Revocations{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rv.Follow(ctx, b, quiet)
	deadline := time.Now().Add(5 * time.Second)
	for !rv.Revoked("ended") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	h := Handler(b, "1.0", rv, nil, quiet)
	if rec := do(h, "GET", "/api/v1/me", "203.0.113.5:1", "Cookie", "overfin-login=ended; overfin-edge="+edge.Sign(key, "ended")); rec.Code != http.StatusUnauthorized {
		t.Errorf("an ended login with its signature: %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/v1/me", "203.0.113.5:1", "Cookie", "overfin-login=live; overfin-edge="+edge.Sign(key, "live")); rec.Code != http.StatusOK {
		t.Errorf("another login: %d", rec.Code)
	}
}

// The cache forgets its access answers each time the events stream starts
// (a change during a break isn't missed), and on each access event.
func TestAccessEvents(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	b := &eventsBackend{fakeBackend: fakeBackend{connected: true, pub: pub}, revoke: "x", access: true}
	var mu sync.Mutex
	forgot := 0
	rv := &Revocations{Access: func() { mu.Lock(); forgot++; mu.Unlock() }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rv.Follow(ctx, b, quiet)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := forgot
		mu.Unlock()
		if n >= 2 {
			return // the stream's start, then its access event
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("forgot %d times", forgot)
}

// headersBackend keeps the headers of the last request it got.
type headersBackend struct {
	fakeBackend
	got http.Header
}

func (h *headersBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	h.got = r.Header.Clone()
	return h.fakeBackend.RoundTrip(r)
}

// What a visitor sends in the gateway's or a proxy's name never reaches the
// backend; the gateway's own headers do.
func TestInternalHeadersDropped(t *testing.T) {
	b := &headersBackend{fakeBackend: fakeBackend{connected: true}}
	h := Handler(b, "1.0", nil, nil, quiet)
	rec := do(h, "GET", "/", "203.0.113.5:4000",
		"Overfin-Check", "1", "Overfin-Client-Addr", "198.51.100.66:1", "X-Real-Ip", "198.51.100.67",
		"Forwarded", "for=198.51.100.68", "X-Forwarded-Host", "evil.example", "X-Forwarded-Proto", "https")
	if rec.Code != 200 {
		t.Fatalf("page: %d", rec.Code)
	}
	for _, name := range []string{"Overfin-Check", "X-Real-Ip", "Forwarded", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-For"} {
		if v := b.got.Get(name); v != "" {
			t.Errorf("%s reached the backend: %q", name, v)
		}
	}
	if v := b.got.Get(link.ClientAddr); v != "203.0.113.5:4000" {
		t.Errorf("the visitor's address: %q", v)
	}
	// Over TLS, the gateway says so itself.
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "203.0.113.5:4000"
	req.TLS = &tls.ConnectionState{}
	h.ServeHTTP(httptest.NewRecorder(), req)
	if v := b.got.Get("X-Forwarded-Proto"); v != "https" {
		t.Errorf("over TLS: %q", v)
	}
}

// PROXY headers that name no visitor keep the proxy's own address: v1
// UNKNOWN, v2 LOCAL, a v2 family other than TCP.
func TestProxyHeadersWithoutVisitor(t *testing.T) {
	if a, err := readProxyHeader(strings.NewReader("PROXY UNKNOWN\r\nrest")); err != nil || a != nil {
		t.Errorf("v1 UNKNOWN: %v %v", a, err)
	}
	v2 := func(command, family byte, body []byte) []byte {
		var h bytes.Buffer
		h.Write(v2Signature)
		h.Write([]byte{0x20 | command, family})
		binary.Write(&h, binary.BigEndian, uint16(len(body)))
		h.Write(body)
		return h.Bytes()
	}
	if a, err := readProxyHeader(bytes.NewReader(v2(0, 0, nil))); err != nil || a != nil {
		t.Errorf("v2 LOCAL: %v %v", a, err)
	}
	if a, err := readProxyHeader(bytes.NewReader(v2(1, 0x31, make([]byte, 216)))); err != nil || a != nil {
		t.Errorf("v2 UNIX: %v %v", a, err)
	}
}

// Past its limit, an address gets 429, told when to try again.
func TestLimitAnswer(t *testing.T) {
	h := Limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	var rec *httptest.ResponseRecorder
	for range 500 {
		rec = httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "203.0.113.9:1"
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			break
		}
	}
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "5" {
		t.Errorf("past the limit: %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

// Requests a browser wouldn't send, over a real connection: a method not
// listed, paths that climb or hide /admin and /link, encoded slashes,
// oversized headers, garbage. None reaches what the gateway refuses, and
// each gets a plain answer.
func TestHostileRequests(t *testing.T) {
	b := &fakeBackend{connected: true}
	srv := httptest.NewServer(Handler(b, "1.0", nil, nil, quiet))
	defer srv.Close()
	raw := func(req string) string {
		c, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(c, req)
		line, _ := bufio.NewReader(c).ReadString('\n')
		return strings.TrimSpace(line)
	}
	for req, want := range map[string]string{
		"TRACE /api/v1/me HTTP/1.1\r\nHost: x\r\n\r\n":                                   "404",
		"DELETE /api/v1/me HTTP/1.1\r\nHost: x\r\n\r\n":                                  "401",
		"GET /api/v1/../../admin/ HTTP/1.1\r\nHost: x\r\n\r\n":                           "",
		"GET /./admin/x HTTP/1.1\r\nHost: x\r\n\r\n":                                     "",
		"GET /link/v1/events HTTP/1.1\r\nHost: x\r\n\r\n":                                "404",
		"GET /%61dmin/ HTTP/1.1\r\nHost: x\r\n\r\n":                                      "404",
		"GET /api%2Fv1%2Fadmin HTTP/1.1\r\nHost: x\r\n\r\n":                              "404",
		"GET /LINK/v1/events HTTP/1.1\r\nHost: x\r\n\r\n":                                "",
		"BREW /coffee HTTP/1.1\r\nHost: x\r\n\r\n":                                       "404",
		"GET / HTTP/1.1\r\nHost: x\r\nX-Big: " + strings.Repeat("a", 2<<20) + "\r\n\r\n": "431",
		"\x16\x03\x01\x02\x00garbage\r\n\r\n":                                            "400",
	} {
		before := len(b.seen)
		got := raw(req)
		if want != "" && !strings.Contains(got, " "+want+" ") && !strings.HasSuffix(got, " "+want) {
			t.Errorf("%.40q: %q, want %s", req, got, want)
		}
		// The backend routes by exact case: /LINK/… is a page there, never
		// the link's own routes.
		for _, s := range b.seen[before:] {
			if p := strings.SplitN(s, " ", 2)[1]; strings.HasPrefix(p, "/admin") || strings.HasPrefix(p, "/link/") || strings.HasPrefix(p, "/apps") {
				t.Errorf("%.40q reached the backend as %s", req, s)
			}
		}
	}
}

// resetBackend answers the events stream as a backend whose database was
// restored: a reset, then its revocations numbered from 1 again; it notes
// where each stream was asked to start.
type resetBackend struct {
	fakeBackend
	mu     sync.Mutex
	asked  []string
	at     []string
	revoke string
}

func (e *resetBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/link/v1/events" {
		return e.fakeBackend.RoundTrip(r)
	}
	e.mu.Lock()
	e.asked = append(e.asked, r.URL.Query().Get("since"))
	e.at = append(e.at, r.URL.Query().Get("at"))
	e.mu.Unlock()
	sum := sha256.Sum256([]byte(e.revoke))
	line := `{"type":"reset"}` + "\n" + `{"type":"revoked","seq":3,"hash":"` + hex.EncodeToString(sum[:]) + `","expires":` + strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + "}\n"
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(line)), Request: r}, nil
}

// After the backend's database was restored, its revocations count from
// lower again: a reset makes the gateway count from its numbers, so a
// revocation numbered below the last it heard of isn't missed, and the
// next stream starts from it.
func TestRevocationsReset(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	b := &resetBackend{fakeBackend: fakeBackend{connected: true, pub: pub}, revoke: "ended after the restore"}
	rv := &Revocations{seq: 50}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rv.Follow(ctx, b, quiet)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		n := len(b.asked)
		b.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !rv.Revoked("ended after the restore") || len(b.asked) < 2 || b.asked[0] != "50" || b.asked[1] != "3" {
		t.Errorf("revoked %v, asked from %v", rv.Revoked("ended after the restore"), b.asked)
	}
	// With the start of the hash it heard under that number, for the
	// backend to tell another restore apart; none before hearing one.
	sum := sha256.Sum256([]byte("ended after the restore"))
	if len(b.at) < 2 || b.at[0] != "" || b.at[1] != hex.EncodeToString(sum[:8]) {
		t.Errorf("told back: %v", b.at)
	}
}

// uriBackend records the request targets the backend gets.
type uriBackend struct {
	fakeBackend
	got []string
}

func (b *uriBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	b.got = append(b.got, r.URL.RequestURI())
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

// A query that doesn't parse whole is refused here: the proxy would drop
// it, and the backend, seeing none, serve a paired server's stream that
// refuses any query. One that parses reaches the backend as it was.
func TestQueriesPassWholeOrNot(t *testing.T) {
	b := &uriBackend{fakeBackend: fakeBackend{connected: true}}
	h := Handler(b, "1.0", nil, nil, quiet)
	for _, q := range []string{"?;", "?%zz", "?a=1;b=2"} {
		if rec := do(h, "GET", "/api/v1/stream/abcdefghijklmnop/file"+q, "203.0.113.5:1234"); rec.Code != 404 {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
	do(h, "GET", "/api/v1/stream/abcdefghijklmnop/file?a=1", "203.0.113.5:1234")
	do(h, "GET", "/api/v1/stream/abcdefghijklmnop/file?", "203.0.113.5:1234")
	// A site page with a query that doesn't parse (pasted, a tracker's)
	// still loads.
	if rec := do(h, "GET", "/search?q=100%", "203.0.113.5:1234"); rec.Code != 200 {
		t.Errorf("a site page with an odd query: %d", rec.Code)
	}
	if len(b.got) != 3 || b.got[0] != "/api/v1/stream/abcdefghijklmnop/file?a=1" || !strings.HasSuffix(b.got[1], "?") {
		t.Errorf("the backend got %q", b.got)
	}
}

// The gateway's 404 is the backend's, byte for byte: a refused path can't
// be told from a federation call whose signature failed there.
func TestNotFoundIsTheBackends(t *testing.T) {
	h := Handler(&fakeBackend{connected: true}, "1.0", nil, nil, quiet)
	rec := do(h, "POST", "/api/v1/federation/nothing", "203.0.113.5:1234")
	want := httptest.NewRecorder()
	problem.Send(want, problem.NotFound, "")
	if rec.Code != 404 || rec.Body.String() != want.Body.String() || rec.Header().Get("Content-Type") != want.Header().Get("Content-Type") {
		t.Errorf("%d %q %q, want %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String(), want.Header().Get("Content-Type"), want.Body.String())
	}
	// Its headers too: those the backend sets on all it answers
	// (server.securityHeaders).
	for name, v := range map[string]string{
		"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
	} {
		if got := rec.Header().Get(name); got != v {
			t.Errorf("%s: %q", name, got)
		}
	}
}
