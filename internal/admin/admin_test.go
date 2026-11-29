package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/password"
)

// memFeatures keeps feature settings in memory, refusing what config would.
type memFeatures struct{ f config.Features }

func (m *memFeatures) Features() config.Features { return m.f }
func (m *memFeatures) SetFeatures(_ context.Context, f config.Features) error {
	for _, p := range f.Plugins.Enable {
		if _, ok := config.KnownPlugins[p]; !ok {
			return io.ErrUnexpectedEOF
		}
	}
	m.f = f
	return nil
}

// testPassword is the test panels' login's password; testHash, its hash,
// made once.
const testPassword = "Panel-pass-2026!"

var testHash = sync.OnceValue(func() string {
	h, err := password.Hash(testPassword)
	if err != nil {
		panic(err)
	}
	return h
})

// newPanel is a panel whose own login is alice's.
func newPanel(t *testing.T) (*Panel, *memFeatures) {
	t.Helper()
	feats := &memFeatures{f: config.DefaultFeatures()}
	p := &Panel{Features: feats, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		PanelAccount: func(context.Context) (string, string, bool, error) { return "alice", testHash(), true, nil }}
	return p, feats
}

// browser keeps cookies by hand and makes requests from a private address.
type browser struct {
	h       http.Handler
	cookies map[string]string
}

func (b *browser) do(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:50000"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return rec
}

// sessionCookie opens a panel session for name, as a sign-in would, and
// returns its cookie.
func sessionCookie(p *Panel, name, subject string) *http.Cookie {
	rec := httptest.NewRecorder()
	p.startSession(rec, httptest.NewRequest("POST", "/admin/login", nil), name, subject)
	return rec.Result().Cookies()[0]
}

// signIn signs in with the panel's own login.
func signIn(t *testing.T, b *browser) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"username": {"alice"}, "password": {testPassword}, "return": {"/admin/"}}
	return b.do("POST", "/admin/login", form.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

func TestOnlyPrivateAddresses(t *testing.T) {
	p, _ := newPanel(t)
	h := p.Handler()
	for _, tc := range []struct {
		peer    string
		headers map[string]string
		ok      bool
	}{
		{"127.0.0.1:1", nil, true},
		{"192.168.1.20:1", nil, true},
		{"172.16.0.2:1", map[string]string{"X-Forwarded-For": "192.168.1.30"}, true},
		{"203.0.113.9:1", nil, false},
		{"172.16.0.2:1", map[string]string{"X-Forwarded-For": "203.0.113.9"}, false},
		{"172.16.0.2:1", map[string]string{"X-Forwarded-For": "192.168.1.1, 198.51.100.4"}, false},
		{"172.16.0.2:1", map[string]string{"Forwarded": `for="[2001:db8::1]:4711"`}, false},
		{"172.16.0.2:1", map[string]string{"X-Real-Ip": "garbage"}, false},
	} {
		req := httptest.NewRequest("GET", "/admin/", nil)
		req.RemoteAddr = tc.peer
		for k, v := range tc.headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if (rec.Code == 200) != tc.ok {
			t.Errorf("%s %v: %d", tc.peer, tc.headers, rec.Code)
		}
	}
}

func TestSignInAndChange(t *testing.T) {
	p, feats := newPanel(t)
	b := &browser{h: p.Handler(), cookies: map[string]string{}}

	if rec := b.do("GET", "/admin/api/features", "", nil); rec.Code != 401 {
		t.Fatalf("before signing in: %d", rec.Code)
	}
	rec := signIn(t, b)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/" {
		t.Fatalf("finish: %d %s", rec.Code, rec.Body)
	}
	if rec := b.do("GET", "/admin/api/session", "", nil); !strings.Contains(rec.Body.String(), `"name":"alice"`) {
		t.Errorf("session: %s", rec.Body)
	}

	f := feats.f
	f.Plugins.Enable = []string{"library"}
	body, _ := json.Marshal(f)
	if rec := b.do("PUT", "/admin/api/features", string(body), map[string]string{"Sec-Fetch-Site": "same-origin"}); rec.Code != 200 {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if !feats.f.Plugins.Enabled("library") {
		t.Error("not applied")
	}
	// From another site: refused.
	if rec := b.do("PUT", "/admin/api/features", string(body), map[string]string{"Sec-Fetch-Site": "cross-site"}); rec.Code != 403 {
		t.Errorf("cross-site change: %d", rec.Code)
	}
	// Activity keeps the session going: changes 20 minutes apart, for an
	// hour, need no new sign-in.
	start := time.Now()
	for m := 20; m <= 60; m += 20 {
		p.now = func() time.Time { return start.Add(time.Duration(m) * time.Minute) }
		if rec := b.do("PUT", "/admin/api/features", string(body), nil); rec.Code != 200 {
			t.Fatalf("change after %d minutes of activity: %d %s", m, rec.Code, rec.Body)
		}
	}
	// Each answer says how long the session has left: half an hour, the
	// panel's to sign itself out then; near its 12 hours, what's left of
	// them.
	if rec := b.do("GET", "/admin/api/session", "", nil); rec.Header().Get("Overfin-Session-Left") != "1800" {
		t.Errorf("time left: %q", rec.Header().Get("Overfin-Session-Left"))
	}
	late := start.Add(12*time.Hour - 10*time.Minute)
	for at := start.Add(80 * time.Minute); at.Before(late); at = at.Add(25 * time.Minute) {
		p.now = func() time.Time { return at }
		b.do("GET", "/admin/api/session", "", nil)
	}
	p.now = func() time.Time { return late }
	if rec := b.do("GET", "/admin/api/session", "", nil); rec.Code != 200 {
		t.Fatalf("near the end: %d", rec.Code)
	} else if left, _ := strconv.Atoi(rec.Header().Get("Overfin-Session-Left")); left > 600 || left < 500 {
		t.Errorf("time left near the end: %d", left)
	}
	// Signed out: no time left said.
	if rec := (&browser{h: p.Handler(), cookies: map[string]string{}}).do("GET", "/admin/api/session", "", nil); rec.Header().Get("Overfin-Session-Left") != "" {
		t.Error("time left said without a session")
	}
	// Half an hour without activity ends it.
	p.now = func() time.Time { return late.Add(35 * time.Minute) }
	if rec := b.do("GET", "/admin/api/features", "", nil); rec.Code != 401 {
		t.Errorf("after 35 idle minutes: %d", rec.Code)
	}
}

func TestPanelPage(t *testing.T) {
	p, _ := newPanel(t)
	b := &browser{h: p.Handler(), cookies: map[string]string{}}
	rec := b.do("GET", "/admin/", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Overfin control panel") {
		t.Errorf("page: %d", rec.Code)
	}
	// The page's built script loads.
	script := regexp.MustCompile(`src="/admin/(assets/[^"]+\.js)"`).FindStringSubmatch(rec.Body.String())
	if script == nil {
		t.Fatalf("no script in the page: %s", rec.Body)
	}
	if rec := b.do("GET", "/admin/"+script[1], "", nil); rec.Code != 200 {
		t.Errorf("script: %d", rec.Code)
	}
}

type fakeModules struct{ mux *http.ServeMux }

func (f fakeModules) Tabs() []Tab {
	return []Tab{
		{Name: "hello", Description: "greets", UI: fstest.MapFS{"panel.js": {Data: []byte("export default () => {}")}}},
		{Name: "plain"}, // no tab
	}
}
func (f fakeModules) AdminRoutes() http.Handler { return f.mux }

func TestModuleTabs(t *testing.T) {
	p, _ := newPanel(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/api/modules/hello/stats", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]int{"visits": 3})
	})
	p.Modules = fakeModules{mux: mux}
	b := &browser{h: p.Handler(), cookies: map[string]string{}}

	// Nothing for strangers.
	for _, path := range []string{"/admin/api/modules", "/admin/api/modules/hello/stats", "/admin/modules/hello/panel.js"} {
		if rec := b.do("GET", path, "", nil); rec.Code != 401 {
			t.Errorf("%s before signing in: %d", path, rec.Code)
		}
	}
	signIn(t, b)
	if body := b.do("GET", "/admin/api/modules", "", nil).Body.String(); !strings.Contains(body, `{"name":"hello","description":"greets","hasTab":true}`) ||
		!strings.Contains(body, `{"name":"plain","hasTab":false}`) {
		t.Errorf("modules: %s", body)
	}
	if rec := b.do("GET", "/admin/api/modules/hello/stats", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"visits":3`) {
		t.Errorf("module admin route: %d %s", rec.Code, rec.Body)
	}
	if rec := b.do("GET", "/admin/modules/hello/panel.js", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "export default") {
		t.Errorf("module tab: %d", rec.Code)
	}
	for _, path := range []string{"/admin/modules/plain/panel.js", "/admin/modules/nope/panel.js", "/admin/api/modules/nope/x"} {
		if rec := b.do("GET", path, "", nil); rec.Code != 404 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

// Configuration errors reach admins in the panel's words: no "config:",
// no keys, one sentence each.
func TestInWords(t *testing.T) {
	err := errors.Join(errors.New("config: limits.pin_attempts must be between 3 and 10"),
		errors.New("config: limits.max_bitrate_kbps must not be negative"))
	want := "Wrong PINs before a lock must be between 3 and 10. The bitrate cap must not be negative."
	if got := inWords(err); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
