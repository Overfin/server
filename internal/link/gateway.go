package link

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrNoBackend is a request the gateway can't send: no backend is
// connected (or the connected one is of another version).
var ErrNoBackend = errors.New("the backend isn't connected")

// handshakeWait bounds a connection's TLS handshake and preamble.
const handshakeWait = 15 * time.Second

// Gateway is the gateway's side of the link: it accepts its backend's
// connection and sends requests on it.
type Gateway struct {
	dir     string
	version string
	code    func() string // the pairing code the operator gave, if any
	logger  *slog.Logger
	id      *Identity

	mu       sync.Mutex
	backend  ed25519.PublicKey // pinned once paired
	cc       *http.ClientConn  // the backend's connection, nil while none
	status   Status
	failures int // wrong codes in a row, for the log
	// wrongLogged is when a wrong code was last logged: the first one is,
	// then at most one line a wrongLogEvery, with the count.
	wrongLogged time.Time
	usage       map[string]Usage // egress traffic, by address
	// mismatchAt is when a backend of another version last tried.
	mismatchAt time.Time
	// strangers counts connections refused for not being this gateway's
	// backend; strangerLogged is when one was last logged.
	strangers      int
	strangerLogged time.Time
}

// wrongLogEvery is how often wrong pairing codes are logged, at most, after
// the first.
const wrongLogEvery = time.Minute

// mismatchFor is how long a backend of another version counts after its
// last try: it tries at least every 30 s while it's there.
const mismatchFor = 2 * time.Minute

// Status is what the gateway knows of its backend.
type Status struct {
	Paired         bool      `json:"paired"`
	Connected      bool      `json:"connected"`
	BackendVersion string    `json:"backendVersion,omitempty"`
	Mismatch       string    `json:"mismatch,omitempty"` // the backend's version, when it isn't the gateway's
	Since          time.Time `json:"since"`              // since when Connected is what it is
	Backend        string    `json:"backend,omitempty"`  // the pinned key's fingerprint
}

// NewGateway loads (or makes) the gateway's key and its pairing from dir.
// code gives the pairing code the operator set, read each time a backend
// asks to pair.
func NewGateway(dir, version string, code func() string, logger *slog.Logger) (*Gateway, error) {
	id, err := LoadIdentity(filepath.Join(dir, "gateway.key"))
	if err != nil {
		return nil, err
	}
	g := &Gateway{dir: dir, version: version, code: code, logger: logger, id: id}
	if b, err := os.ReadFile(filepath.Join(dir, "backend.pub")); err == nil {
		k, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%s isn't a backend's key", filepath.Join(dir, "backend.pub"))
		}
		g.backend = k
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	g.status = Status{Paired: g.backend != nil, Since: time.Now()}
	if g.backend != nil {
		g.status.Backend = Fingerprint(g.backend)
	}
	return g, nil
}

// BackendKey is the paired backend's key, nil while unpaired: the gateway
// checks the backend's edge signatures with it (package edge).
func (g *Gateway) BackendKey() ed25519.PublicKey {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.backend
}

// Public is the gateway's own key.
func (g *Gateway) Public() ed25519.PublicKey { return g.id.Public() }

// Status is what the gateway knows of its backend now. A backend of
// another version that stopped trying no longer counts.
func (g *Gateway) Status() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.status
	if time.Since(g.mismatchAt) > mismatchFor {
		st.Mismatch = ""
	}
	return st
}

// tlsConfig is the TLS side of a backend's connection: the gateway's own
// key, the backend's required (checked in the preamble).
func (g *Gateway) tlsConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{g.id.cert},
		ClientAuth:   tls.RequireAnyClientCert,
		NextProtos:   []string{ALPN, EgressALPN},
		MinVersion:   tls.VersionTLS13,
	}
}

// Share has the gateway's own HTTPS server take the backend's connections
// too, told apart from visitors by their ALPN name: srv's TLS settings
// stay as they are for everyone else (Let's Encrypt's checks included).
func (g *Gateway) Share(srv *http.Server) {
	base := srv.TLSConfig
	prev := base.GetConfigForClient
	base.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if slices.Contains(hello.SupportedProtos, ALPN) || slices.Contains(hello.SupportedProtos, EgressALPN) {
			return g.tlsConfig(), nil
		}
		if prev != nil {
			return prev(hello)
		}
		return nil, nil
	}
	if srv.TLSNextProto == nil {
		// A map without "h2" is Go's old way of turning HTTP/2 off: say
		// which protocols visitors get, so they keep HTTP/2.
		if srv.Protocols == nil {
			p := new(http.Protocols)
			p.SetHTTP1(true)
			p.SetHTTP2(true)
			srv.Protocols = p
		}
		srv.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){}
	}
	srv.TLSNextProto[ALPN] = func(_ *http.Server, c *tls.Conn, _ http.Handler) { g.Serve(c) }
	srv.TLSNextProto[EgressALPN] = func(_ *http.Server, c *tls.Conn, _ http.Handler) { g.Serve(c) }
}

// Listen takes the backend's connections on a listener of their own (a
// gateway behind a proxy that handles its HTTPS, or without HTTPS), until
// ctx ends.
func (g *Gateway) Listen(ctx context.Context, addr string) error {
	ln, err := tls.Listen("tcp", addr, g.tlsConfig())
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); ln.Close() }()
	// A failure to accept (out of file descriptors, say) is waited out, as
	// net/http does, rather than ending the gateway.
	var wait time.Duration
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			wait = min(max(2*wait, 5*time.Millisecond), time.Second)
			g.logger.Warn("link: accepting a connection failed", "err", err, "retry in", wait)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(wait):
			}
			continue
		}
		wait = 0
		go g.Serve(c.(*tls.Conn))
	}
}

// Serve runs one backend connection: the handshake and preamble, then
// HTTP/2 with the gateway as the client, until the connection ends.
func (g *Gateway) Serve(c *tls.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(handshakeWait))
	if err := c.Handshake(); err != nil {
		return
	}
	cs := c.ConnectionState()
	pub, err := peerKey(cs)
	if err != nil {
		return
	}
	switch cs.NegotiatedProtocol {
	case EgressALPN:
		g.serveEgress(c, pub)
		return
	case ALPN:
	default:
		return
	}
	reply, ok := g.preamble(c, pub)
	if _, err := io.WriteString(c, reply+"\n"); err != nil || !ok {
		return
	}
	c.SetDeadline(time.Time{})
	cc, err := clientConn(context.Background(), c)
	if err != nil {
		g.logger.Warn("link: the backend's connection failed", "err", err)
		return
	}
	ended := make(chan struct{})
	var once sync.Once
	cc.SetStateHook(func(cc *http.ClientConn) {
		if cc.Err() != nil {
			once.Do(func() { close(ended) })
		}
	})
	g.connected(cc)
	defer g.disconnected(cc)
	<-ended
}

// stranger logs a refused connection, the first time and then once a
// minute at most (g.mu held), with how many there were.
func (g *Gateway) stranger(msg string, args ...any) {
	g.strangers++
	if now := time.Now(); g.strangers == 1 || now.Sub(g.strangerLogged) >= wrongLogEvery {
		g.strangerLogged = now
		g.logger.Warn(msg, append(args, "attempts", g.strangers)...)
	}
}

// preamble reads the backend's line and says what to answer, and whether
// HTTP/2 follows.
func (g *Gateway) preamble(c io.Reader, pub ed25519.PublicKey) (string, bool) {
	f, err := readLine(c)
	if err != nil || len(f) < 3 || f[0] != preambleTag {
		return "NO preamble", false
	}
	mode, version := f[1], f[2]
	g.mu.Lock()
	defer g.mu.Unlock()
	// Another version is refused before anything else, pairing included:
	// both sides must be the same release.
	// Anyone can connect and say anything: only this gateway's backend
	// (or, before pairing, any) shows its version on the gateway's pages,
	// and what strangers say is logged once a minute at most.
	ours := g.backend == nil || bytes.Equal(pub, g.backend)
	if version != g.version {
		if ours {
			if g.status.Mismatch != version {
				g.logger.Warn("link: the backend's version isn't the gateway's", "backend", version, "gateway", g.version)
			}
			g.status.Mismatch, g.mismatchAt = version, time.Now()
		} else {
			g.stranger("link: a backend that isn't this gateway's, of another version, was refused", "backend", version, "gateway", g.version)
		}
		// Its version is told only to this gateway's own backend: a
		// stranger learns nothing of what runs here.
		if g.backend != nil && bytes.Equal(pub, g.backend) {
			return "NO version " + g.version, false
		}
		return "NO version", false
	}
	switch mode {
	case "link":
		if g.backend == nil || !bytes.Equal(pub, g.backend) {
			g.stranger("link: a backend that isn't this gateway's was refused", "key", Fingerprint(pub))
			return "NO not-paired", false
		}
	case "pair":
		if len(f) < 4 {
			return "NO preamble", false
		}
		theirs, err := hexProof(f[3])
		if err != nil {
			return "NO preamble", false
		}
		code, err := codeBytes(g.code())
		if err != nil {
			g.stranger("link: a backend asked to pair, but this gateway has no pairing code (OVERFIN_PAIRING)")
			return "NO no-code", false
		}
		sum := sha256.Sum256(code)
		// Every code used is remembered, by its hash, one a line.
		// One that can't be read pairs nothing: taken as none, a spent
		// code would pair again, and the rewrite would drop the others.
		used, err := os.ReadFile(filepath.Join(g.dir, "used-code"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			g.logger.Error("link: the used codes couldn't be read, so nothing is paired", "err", err)
			return "NO error", false
		}
		// A spent code pairs again only the backend it paired: one that
		// didn't hear the answer (the connection lost on the last line)
		// tries again with it, and is answered as the first time.
		spent := slices.Contains(strings.Fields(string(used)), hex.EncodeToString(sum[:]))
		again := spent && g.backend != nil && bytes.Equal(pub, g.backend)
		if spent && !again {
			g.stranger("link: a backend asked to pair with a code already used; make a new one on the backend")
			return "NO code-used", false
		}
		if subtle.ConstantTimeCompare(theirs, proof(code, "backend", g.id.Public(), pub)) != 1 {
			g.failures++
			// Counted every time, logged the first time and then once a
			// minute at most: many tries can't flood the log.
			if now := time.Now(); g.failures == 1 || now.Sub(g.wrongLogged) >= wrongLogEvery {
				g.wrongLogged = now
				g.logger.Warn("link: a backend asked to pair with another code", "attempts", g.failures)
			}
			return "NO wrong-code", false
		}
		if again {
			return "OK " + hex.EncodeToString(proof(code, "gateway", g.id.Public(), pub)), true
		}
		// The code is spent before anything else is kept: a crash or a
		// failed write between the two leaves it spent (pair again with a
		// new one), never usable twice. One that can't be marked used pairs
		// nothing.
		if err := writeFile(filepath.Join(g.dir, "used-code"), append(used, hex.EncodeToString(sum[:])+"\n"...)); err != nil {
			g.logger.Error("link: the used code couldn't be saved, so nothing is paired", "err", err)
			return "NO error", false
		}
		if err := writeFile(filepath.Join(g.dir, "backend.pub"), []byte(hex.EncodeToString(pub)+"\n")); err != nil {
			g.logger.Error("link: the backend's key couldn't be saved", "err", err)
			return "NO error", false
		}
		g.failures = 0
		g.backend = pub
		g.status.Paired, g.status.Backend = true, Fingerprint(pub)
		g.logger.Info("link: paired with a backend", "key", Fingerprint(pub))
		return "OK " + hex.EncodeToString(proof(code, "gateway", g.id.Public(), pub)), true
	default:
		return "NO preamble", false
	}
	return "OK", true
}

func (g *Gateway) connected(cc *http.ClientConn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cc != nil {
		g.cc.Close() // a backend that came back: its former connection is gone
	}
	g.cc = cc
	g.status.Connected, g.status.Mismatch, g.status.BackendVersion, g.status.Since = true, "", g.version, time.Now()
	g.logger.Info("link: the backend is connected")
}

func (g *Gateway) disconnected(cc *http.ClientConn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cc != cc {
		return
	}
	g.cc = nil
	g.status.Connected, g.status.Since = false, time.Now()
	g.logger.Warn("link: the backend's connection ended")
}

// RoundTrip sends a request to the backend over the link.
func (g *Gateway) RoundTrip(req *http.Request) (*http.Response, error) {
	g.mu.Lock()
	cc := g.cc
	g.mu.Unlock()
	if cc == nil {
		return nil, ErrNoBackend
	}
	r := req.Clone(req.Context())
	r.URL.Scheme, r.URL.Host = "http", "backend"
	// The visitor's host goes on (the address a screen is shown, without
	// site.url); the gateway's own requests name the backend.
	if r.Host == "" {
		r.Host = "backend"
	}
	return cc.RoundTrip(r)
}

// Client sends requests to the backend over the link.
func (g *Gateway) Client() *http.Client { return &http.Client{Transport: g} }

// Wait waits until the backend is connected, or ctx ends.
func (g *Gateway) Wait(ctx context.Context) error {
	for !g.Status().Connected {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

// Close ends the backend's connection (the gateway is stopping).
func (g *Gateway) Close() {
	g.mu.Lock()
	cc := g.cc
	g.mu.Unlock()
	if cc != nil {
		cc.Close()
	}
}
