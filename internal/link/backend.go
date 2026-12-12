package link

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/overfin/server/internal/edge"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Backend is the backend's side of the link: it connects out to its
// gateway, keeps the connection open (connecting again whenever it ends),
// and answers the gateway's requests with handler.
type Backend struct {
	// OnPaired, when set, runs once a pairing succeeds (the one-machine
	// setup deletes the code it shared).
	OnPaired func()

	dir     string
	version string
	handler http.Handler
	logger  *slog.Logger
	id      *Identity

	mux      *http.ServeMux // the gateway's own questions (linkRoutes)
	egressMu sync.Mutex
	egress   map[string]time.Time // addresses the backend asked to reach, when
}

// pairing is the backend's side of the pairing, in its folder.
type pairing struct {
	Address    string `json:"address"`              // the gateway's, host:port
	ServerName string `json:"serverName,omitempty"` // the name sent in TLS (a proxy in front routes on it)
	Gateway    string `json:"gateway,omitempty"`    // its key, hex, once paired
	Code       string `json:"code,omitempty"`       // a code waiting to be used

	// repair: pair with the code even though the gateway's key is the
	// one pinned, which no longer knows this backend's (this backend's
	// key replaced, as after a theft): never saved.
	repair bool
}

// NewBackend loads (or makes) the backend's key from dir.
func NewBackend(dir, version string, handler http.Handler, logger *slog.Logger) (*Backend, error) {
	id, err := LoadIdentity(filepath.Join(dir, "backend.key"))
	if err != nil {
		return nil, err
	}
	b := &Backend{dir: dir, version: version, logger: logger, id: id}
	b.handler = b.linkRoutes(withClientAddr(checkOnly(handler)))
	return b, nil
}

// SignEdge signs a visitor's login cookie for the gateway's first check
// (package edge), with the backend's link key, which the gateway pinned.
func (b *Backend) SignEdge(login string) string { return edge.Sign(b.id.key, login) }

func (b *Backend) pairingPath() string { return filepath.Join(b.dir, "pairing.json") }

func (b *Backend) load() (pairing, error) {
	var p pairing
	data, err := os.ReadFile(b.pairingPath())
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal(data, &p)
}

func (b *Backend) save(p pairing) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(b.pairingPath(), data)
}

// Pair starts pairing with the gateway at address (host:port; serverName,
// when empty, is its host): it makes a one-time code, for the operator to
// give the gateway (OVERFIN_PAIRING). The running backend uses it at its
// next attempt; the former gateway stays paired until the new pairing
// succeeds.
func (b *Backend) Pair(address, serverName string) (string, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("the gateway's address, as host:port: %w", err)
	}
	if serverName == "" {
		serverName = host
	}
	code, err := NewCode()
	if err != nil {
		return "", err
	}
	p, err := b.load()
	if err != nil {
		return "", err
	}
	p.Address, p.ServerName, p.Code = address, serverName, code
	return code, b.save(p)
}

// State says whether the backend is paired with a gateway, and whether a
// pairing code waits to be used.
func (b *Backend) State() (paired, pending bool, err error) {
	p, err := b.load()
	return p.Gateway != "", p.Code != "", err
}

// Unpair forgets the gateway paired (or waiting to be), and says at which
// address it was, "" for none. The running backend stops reaching it at
// its next attempt; a gateway beside it, on the socket, isn't concerned.
func (b *Backend) Unpair() (string, error) {
	p, err := b.load()
	if err != nil || p.Address == "" {
		return "", err
	}
	if err := os.Remove(b.pairingPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return p.Address, nil
}

// Address is the paired (or pairing) gateway's address, "" for none.
func (b *Backend) Address() (string, error) {
	p, err := b.load()
	return p.Address, err
}

// errRefused is the gateway's refusal: no point trying again soon.
type errRefused struct{ reason string }

func (e errRefused) Error() string { return e.reason }

// Run keeps the backend connected to its gateway until ctx ends.
func (b *Backend) Run(ctx context.Context) {
	wait := time.Second
	said := ""
	for ctx.Err() == nil {
		p, err := b.load()
		switch {
		case err != nil:
			b.logger.Error("link: the pairing file can't be read", "err", err)
		case p.Address == "":
			if said != "unpaired" {
				b.logger.Info("link: no remote gateway (overfin-backend -pair <its address> pairs one)")
				said = "unpaired"
			}
		default:
			started := time.Now()
			err := b.connect(ctx, p)
			msg := "link: the connection ended"
			var refused errRefused
			switch {
			case ctx.Err() != nil:
				return
			case errors.As(err, &refused):
				msg, wait = "link: the gateway refused the connection", 30*time.Second
			case time.Since(started) > time.Minute:
				wait = time.Second
			}
			if err != nil && err.Error() != said {
				b.logger.Warn(msg, "err", err)
				said = err.Error()
			} else if err == nil {
				said = ""
			}
		}
		select {
		case <-time.After(jittered(wait)):
		case <-ctx.Done():
			return
		}
		wait = min(2*wait, 30*time.Second)
	}
}

// jittered is d give or take a fifth, so a backend coming back after a
// gateway that keeps restarting doesn't keep its rhythm.
func jittered(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

// connect makes one connection to the gateway and serves it until it ends.
func (b *Backend) connect(ctx context.Context, p pairing) error {
	var pinned ed25519.PublicKey
	if p.Gateway != "" {
		k, err := hex.DecodeString(p.Gateway)
		if err != nil || len(k) != ed25519.PublicKeySize {
			return errors.New("the gateway's saved key isn't a key")
		}
		pinned = k
	}
	if pinned == nil && p.Code == "" {
		return errors.New("no gateway paired and no pairing code")
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", p.Address)
	if err != nil {
		return err
	}
	c := tls.Client(raw, &tls.Config{
		Certificates: []tls.Certificate{b.id.cert},
		NextProtos:   []string{ALPN},
		ServerName:   p.ServerName,
		MinVersion:   tls.VersionTLS13,
		// The gateway's key is checked below, against the pinned one or
		// the pairing's proof: no certificate authority.
		InsecureSkipVerify: true,
	})
	defer c.Close()
	c.SetDeadline(time.Now().Add(handshakeWait))
	if err := c.HandshakeContext(ctx); err != nil {
		return fmt.Errorf("TLS with the gateway: %w", err)
	}
	cs := c.ConnectionState()
	if cs.NegotiatedProtocol != ALPN {
		return errors.New("that address doesn't answer as an Overfin gateway")
	}
	gw, err := peerKey(cs)
	if err != nil {
		return err
	}
	pairingNow := p.Code != "" && (p.repair || pinned == nil || !bytes.Equal(gw, pinned))
	if !pairingNow && !bytes.Equal(gw, pinned) {
		return errRefused{"the gateway's key isn't the paired one: pair again (overfin-backend -pair)"}
	}
	var code []byte
	if pairingNow {
		if code, err = codeBytes(p.Code); err != nil {
			return err
		}
		_, err = fmt.Fprintf(c, "%s pair %s %s\n", preambleTag, b.version, hex.EncodeToString(proof(code, "backend", gw, b.id.Public())))
	} else {
		_, err = fmt.Fprintf(c, "%s link %s\n", preambleTag, b.version)
	}
	if err != nil {
		return err
	}
	f, err := readLine(c)
	if err != nil {
		return fmt.Errorf("the gateway's answer: %w", err)
	}
	if len(f) == 0 || f[0] != "OK" {
		// The gateway pinned, but it doesn't know this backend's key, and
		// a code waits: pair with it at once. Linking first keeps the
		// gateway paired until the new pairing works.
		if !pairingNow && p.Code != "" && len(f) > 1 && f[1] == "not-paired" {
			c.Close()
			p.repair = true
			return b.connect(ctx, p)
		}
		return refusal(f, b.version)
	}
	if pairingNow {
		if len(f) < 2 {
			return errors.New("the gateway's answer has no proof")
		}
		theirs, err := hexProof(f[1])
		if err != nil || subtle.ConstantTimeCompare(theirs, proof(code, "gateway", gw, b.id.Public())) != 1 {
			return errRefused{"the gateway didn't prove it has the pairing code: not paired"}
		}
		p.Gateway, p.Code = hex.EncodeToString(gw), ""
		if err := b.save(p); err != nil {
			return err
		}
		b.logger.Info("link: paired with the gateway", "address", p.Address, "key", Fingerprint(gw))
		if b.OnPaired != nil {
			b.OnPaired()
		}
	}
	c.SetDeadline(time.Time{})
	b.logger.Info("link: connected to the gateway", "address", p.Address)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	go b.watchPairing(ctx, cancel, p.Address, hex.EncodeToString(gw))
	serveConn(ctx, c, b.handler)
	return io.EOF
}

// pairingCheckEvery is how often a connected backend reads its pairing
// again: unpaired (-unpair, run beside it) or paired elsewhere, the link
// ends then, not when it next drops (rule 120).
var pairingCheckEvery atomic.Int64 // nanoseconds; 0 for 2 s (tests set it)

func pairingCheck() time.Duration {
	if d := pairingCheckEvery.Load(); d > 0 {
		return time.Duration(d)
	}
	return 2 * time.Second
}

// watchPairing ends the connection (cancel) once the pairing saved is no
// longer this gateway at this address, until ctx ends.
func (b *Backend) watchPairing(ctx context.Context, cancel context.CancelFunc, address, gateway string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pairingCheck()):
		}
		p, err := b.load()
		if err == nil && (p.Address != address || p.Gateway != gateway) {
			b.logger.Info("link: the gateway was unpaired: its connection ends", "address", address)
			cancel()
			return
		}
	}
}

// refusal explains the gateway's NO.
func refusal(f []string, version string) error {
	if len(f) < 2 {
		return errRefused{"the gateway refused"}
	}
	switch f[1] {
	case "version":
		// The gateway names its version only to the backend it's paired
		// with; before pairing, its own log says which it runs.
		if len(f) > 2 {
			return errRefused{fmt.Sprintf("the gateway runs version %s, this backend %s: both must be the same version", f[2], version)}
		}
		return errRefused{fmt.Sprintf("the gateway runs another version than this backend's (%s; its log names its own): both must be the same version", version)}
	case "not-paired":
		return errRefused{"the gateway isn't paired with this backend: pair again (overfin-backend -pair)"}
	case "no-code":
		return errRefused{"the gateway has no pairing code: set OVERFIN_PAIRING there"}
	case "code-used":
		return errRefused{"the gateway has already used that code: make a new one (overfin-backend -pair)"}
	case "wrong-code":
		return errRefused{"the gateway has another pairing code"}
	default:
		return errRefused{"the gateway refused: " + f[1]}
	}
}

// ClientAddr is the header in which the gateway gives the backend each
// request's visitor address (host:port). The backend trusts it because it
// comes over the link, which only the paired gateway can use; it's taken
// off before the backend's own code sees the request.
const ClientAddr = "Overfin-Client-Addr"

// withClientAddr makes the visitor's address the request's own, for the
// backend's limits and logs.
func withClientAddr(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get(ClientAddr); v != "" {
			if ap, err := netip.ParseAddrPort(v); err == nil {
				r.RemoteAddr = ap.String()
			}
		}
		r.Header.Del(ClientAddr)
		next.ServeHTTP(w, r)
	})
}

// CheckOnly is the header with which the gateway asks whether a visitor may
// have what they asked for, without the bytes (its cache has them): the
// backend runs the request as usual, its access checks included, and
// answers its status and headers only, 204 for 200. The gateway sets it
// only on its own questions, never passes a visitor's.
const CheckOnly = "Overfin-Check"

// checkOnly answers a gateway's check without the body.
func checkOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(CheckOnly) == "" {
			next.ServeHTTP(w, r)
			return
		}
		r.Header.Del(CheckOnly)
		next.ServeHTTP(&headersOnly{ResponseWriter: w}, r)
	})
}

// headersOnly keeps a response's status and headers, drops its body, and
// turns a 200 into a 204.
type headersOnly struct {
	http.ResponseWriter
	wrote bool
}

func (h *headersOnly) WriteHeader(status int) {
	if h.wrote {
		return
	}
	h.wrote = true
	h.Header().Del("Content-Length")
	if status == http.StatusOK {
		status = http.StatusNoContent
	}
	h.ResponseWriter.WriteHeader(status)
}

func (h *headersOnly) Write(b []byte) (int, error) {
	if !h.wrote {
		h.WriteHeader(http.StatusOK)
	}
	return len(b), nil
}
