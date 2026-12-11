package personal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/overfin/server/internal/upstream"
)

// Server is another Jellyfin server, the one this site replaces, as the
// history copy reads it: signed in as one of its users, only what it takes
// to read their history (SECURITY.md rule 87). The address is the
// operator's; what the server sends is bounded, its IDs checked, its
// redirects never followed and its error text never passed on.
type Server struct {
	base url.URL
	http *http.Client
}

// maxResponse bounds every answer read from the other server.
const maxResponse = 4 << 20 // 4 MiB

// CheckURL accepts only a plain http(s) base address: no credentials,
// query or fragment.
func CheckURL(raw string) error {
	if raw == "" {
		return errors.New("is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("must start with http:// or https://")
	}
	if u.Host == "" {
		return errors.New("must include a host")
	}
	if u.User != nil {
		return errors.New("must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must not contain a query or fragment")
	}
	return nil
}

// NewServer is the server at baseURL, checked by CheckURL.
func NewServer(baseURL string) (*Server, error) {
	if err := CheckURL(baseURL); err != nil {
		return nil, err
	}
	u, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		return nil, err
	}
	c := &http.Client{Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if u.Scheme == "http" {
		// Plain HTTP carries the person's password in clear: only to this
		// machine or the local network, its address checked as dialed (no
		// proxy in between).
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = nil
		t.DialContext = dialPrivate
		c.Transport = t
	}
	return &Server{base: *u, http: c}, nil
}

// ErrPlainPublic is an http:// address that isn't on this machine or the
// local network.
var ErrPlainPublic = errors.New("other server: an http:// address must be on this machine or the local network; use https://")

// dialPrivate connects to addr only at a private or loopback address: its
// host looked up once, every address checked, one of them dialed.
func dialPrivate(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if ip = ip.Unmap(); !ip.IsPrivate() && !ip.IsLoopback() {
			return nil, ErrPlainPublic
		}
	}
	var last error = ErrPlainPublic
	for _, ip := range ips {
		c, err := (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// StatusError is a non-success answer. Only the status is kept.
type StatusError struct {
	Op     string
	Status int
}

func (e *StatusError) Error() string { return fmt.Sprintf("other server: %s: HTTP %d", e.Op, e.Status) }

// IsStatus reports whether err is a StatusError with the given status.
func IsStatus(err error, status int) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == status
}

// Auth is a sign-in there: its token, and the device it names.
type Auth struct {
	Token    string
	DeviceID string
}

// header is the server's Authorization header. Values are quoted, so they
// must not hold quotes; the device IDs and tokens used never do.
func header(a Auth) string {
	h := fmt.Sprintf(`MediaBrowser Client="Overfin", Device="Overfin", DeviceId=%q, Version="1"`, a.DeviceID)
	if a.Token != "" {
		h += fmt.Sprintf(`, Token=%q`, a.Token)
	}
	return h
}

// do sends one request: path fixed by the caller, query values encoded, in
// sent as JSON when not nil, out decoded when not nil.
func (s *Server) do(ctx context.Context, op, method, path string, query url.Values, a Auth, in, out any) error {
	u := s.base
	u.Path += path
	u.RawQuery = query.Encode()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", header(a))
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("other server: %s: %w", op, upstream.Plain(err))
	}
	defer res.Body.Close()
	limited := io.LimitReader(res.Body, maxResponse)
	if res.StatusCode < 200 || res.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, limited)
		return &StatusError{Op: op, Status: res.StatusCode}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, limited)
		return nil
	}
	if err := json.NewDecoder(limited).Decode(out); err != nil {
		return fmt.Errorf("other server: %s: decoding the answer: %w", op, err)
	}
	return nil
}

var guidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{12}$`)

// NormalizeID checks an ID the server sent (a GUID, with or without
// dashes) and gives it as 32 lowercase hex characters (SECURITY.md rule 2).
func NormalizeID(id string) (string, error) {
	if !guidPattern.MatchString(id) {
		return "", errors.New("other server: malformed ID")
	}
	return strings.ToLower(strings.ReplaceAll(id, "-", "")), nil
}

// ServerID is the server's own ID, the same at whatever address it's
// reached, no sign-in needed.
func (s *Server) ServerID(ctx context.Context) (string, error) {
	var info struct{ Id string }
	if err := s.do(ctx, "public information", http.MethodGet, "/System/Info/Public", nil, Auth{DeviceID: "overfin-migration"}, nil, &info); err != nil {
		return "", err
	}
	return NormalizeID(info.Id)
}

// Authenticate signs in as a user and gives its token and ID.
func (s *Server) Authenticate(ctx context.Context, deviceID, username, password string) (token, userID string, err error) {
	var out struct {
		AccessToken string
		User        struct{ Id string }
	}
	in := map[string]string{"Username": username, "Pw": password}
	if err := s.do(ctx, "sign-in", http.MethodPost, "/Users/AuthenticateByName", nil, Auth{DeviceID: deviceID}, in, &out); err != nil {
		return "", "", err
	}
	if out.AccessToken == "" {
		return "", "", errors.New("other server: sign-in: no token in the answer")
	}
	id, err := NormalizeID(out.User.Id)
	if err != nil {
		return "", "", err
	}
	return out.AccessToken, id, nil
}

// Logout ends the sign-in a token belongs to, which revokes the token.
func (s *Server) Logout(ctx context.Context, a Auth) error {
	return s.do(ctx, "sign-out", http.MethodPost, "/Sessions/Logout", nil, a, nil, nil)
}

// item holds the fields the copy reads from the server's items; anything
// else it sends (file paths among them) is never decoded.
type item struct {
	Id                string
	Type              string
	ProviderIds       map[string]string
	UserData          *userData
	SeriesId          string
	ParentIndexNumber *int
	IndexNumber       *int
}

type userData struct {
	PlaybackPositionTicks int64
	PlayCount             int
	IsFavorite            bool
	Played                bool
	LastPlayedDate        string
}

// query is one listing of a user's items.
type query struct {
	Types      []string
	IsPlayed   bool
	IsFavorite bool
	Resumable  bool
	IDs        []string // checked by the caller
	StartIndex int
	Limit      int
}

// items lists a user's items, with their IDs elsewhere and their user data.
func (s *Server) items(ctx context.Context, a Auth, userID string, q query) ([]item, error) {
	v := url.Values{}
	v.Set("userId", userID)
	v.Set("fields", "ProviderIds")
	v.Set("enableUserData", "true")
	v.Set("enableImages", "false")
	v.Set("startIndex", strconv.Itoa(q.StartIndex))
	v.Set("limit", strconv.Itoa(q.Limit))
	if len(q.IDs) > 0 {
		v.Set("ids", strings.Join(q.IDs, ","))
	} else {
		v.Set("recursive", "true")
	}
	if len(q.Types) > 0 {
		v.Set("includeItemTypes", strings.Join(q.Types, ","))
	}
	if q.IsPlayed {
		v.Set("isPlayed", "true")
	}
	if q.IsFavorite {
		v.Set("isFavorite", "true")
	}
	if q.Resumable {
		v.Set("filters", "IsResumable")
	}
	var out struct{ Items []item }
	if err := s.do(ctx, "items", http.MethodGet, "/Items", v, a, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}
