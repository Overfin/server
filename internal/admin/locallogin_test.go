package admin

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/provision"
)

func localPanel(t *testing.T) http.Handler {
	t.Helper()
	hash, err := password.Hash("Panel-pass-2026!")
	if err != nil {
		t.Fatal(err)
	}
	p := &Panel{Features: &memFeatures{f: config.DefaultFeatures()}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		PanelAccount: func(context.Context) (string, string, bool, error) { return "operator", hash, true, nil }}
	return p.Handler()
}

func localSignInTry(h http.Handler, from, user, pw, origin string) *httptest.ResponseRecorder {
	form := url.Values{"username": {user}, "password": {pw}, "return": {"/admin/"}}
	req := httptest.NewRequest("POST", "/admin/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = from
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestLocalLogin(t *testing.T) {
	h := localPanel(t)

	// The form, and its stylesheet.
	for path, want := range map[string]string{"/admin/login": "text/html", "/admin/login.css": "text/css"} {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "192.168.1.5:4000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), want) {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}

	if rec := localSignInTry(h, "192.168.1.5:4000", "operator", "wrong-pass-2026!", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", rec.Code)
	}
	if rec := localSignInTry(h, "192.168.1.5:4000", "someone", "Panel-pass-2026!", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong username: %d", rec.Code)
	}
	rec := localSignInTry(h, "192.168.1.5:4000", "operator", "Panel-pass-2026!", "http://example.com")
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Set-Cookie"), cookieName+"=") {
		t.Fatalf("right login: %d %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	// The session it opened answers.
	req := httptest.NewRequest("GET", "/admin/api/session", nil)
	req.RemoteAddr = "192.168.1.5:4000"
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	srec := httptest.NewRecorder()
	h.ServeHTTP(srec, req)
	if srec.Code != 200 || !strings.Contains(srec.Body.String(), "operator") {
		t.Errorf("session: %d %s", srec.Code, srec.Body.String())
	}

	// The panel's own form, as a browser sends it (no-referrer: "null").
	if rec := localSignInTry(h, "192.168.1.5:4000", "operator", "Panel-pass-2026!", "null"); rec.Code != http.StatusSeeOther {
		t.Errorf("origin null: %d", rec.Code)
	}
	// Another site's form: refused.
	if rec := localSignInTry(h, "192.168.1.5:4000", "operator", "Panel-pass-2026!", "https://evil.example"); rec.Code != http.StatusNotFound {
		t.Errorf("another origin: %d", rec.Code)
	}
	// From the internet: the panel isn't there.
	if rec := localSignInTry(h, "203.0.113.9:4000", "operator", "Panel-pass-2026!", ""); rec.Code != http.StatusNotFound {
		t.Errorf("public address: %d", rec.Code)
	}
}

// Five wrong tries from an address, then that address waits, the right
// password too; another address still may try.
func TestLocalLoginTries(t *testing.T) {
	h := localPanel(t)
	for i := 0; i < localPerAddress; i++ {
		localSignInTry(h, "10.20.30.7:1", "operator", "nope-nope-2026!", "")
	}
	if rec := localSignInTry(h, "10.20.30.7:1", "operator", "Panel-pass-2026!", ""); rec.Code != http.StatusTooManyRequests {
		t.Errorf("after %d wrong tries: %d", localPerAddress, rec.Code)
	}
	if rec := localSignInTry(h, "10.20.30.8:1", "operator", "Panel-pass-2026!", ""); rec.Code != http.StatusSeeOther {
		t.Errorf("another address: %d", rec.Code)
	}
}

// Wrong tries sent together are counted as they come, not once their
// password is checked: no more than five are checked. Signing in counts
// for nothing.
func TestLocalLoginTriesTogether(t *testing.T) {
	h := localPanel(t)
	for i := 0; i < localPerAddress+2; i++ {
		if rec := localSignInTry(h, "10.20.30.9:1", "operator", "Panel-pass-2026!", ""); rec.Code != http.StatusSeeOther {
			t.Fatalf("signing in, %d: %d", i, rec.Code)
		}
	}
	var wg sync.WaitGroup
	codes := make(chan int, 4*localPerAddress)
	for i := 0; i < 4*localPerAddress; i++ {
		wg.Go(func() { codes <- localSignInTry(h, "10.20.30.7:1", "operator", "nope-nope-2026!", "").Code })
	}
	wg.Wait()
	close(codes)
	checked := 0
	for c := range codes {
		if c == http.StatusUnauthorized {
			checked++
		}
	}
	if checked > localPerAddress {
		t.Errorf("%d tries checked, at most %d", checked, localPerAddress)
	}
}

// The sign-in page: its icon, the panel's, reachable signed out; the
// cursor in the username at first, in the password after a wrong one (the
// username is kept); the form no wider than a phone.
func TestLocalLoginPage(t *testing.T) {
	h := localPanel(t)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "192.168.1.5:4000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	first := get("/admin/login").Body.String()
	if !strings.Contains(first, `<link rel="icon" href="/admin/logo.svg">`) {
		t.Errorf("no icon: %s", first)
	}
	if rec := get("/admin/logo.svg"); rec.Code != 200 {
		t.Errorf("the icon signed out: %d", rec.Code)
	}
	if !strings.Contains(first, `required autofocus value=""`) || strings.Contains(first, `current-password" required autofocus`) {
		t.Errorf("at first, the cursor isn't in the username: %s", first)
	}
	wrong := localSignInTry(h, "192.168.1.6:4000", "operator", "wrong-pass-2026!", "").Body.String()
	if !strings.Contains(wrong, `current-password" required autofocus`) || strings.Contains(wrong, `required autofocus value=`) {
		t.Errorf("after a wrong password, the cursor isn't in the password: %s", wrong)
	}
	if css := get("/admin/login.css").Body.String(); !strings.Contains(css, "form{box-sizing:border-box;") {
		t.Errorf("the form's width doesn't count its padding: %s", css)
	}
	// The theme chosen in the panel (its switch), set before the first
	// paint by the kit's script, served signed out too.
	if !strings.Contains(first, `<script src="/admin/theme-head.js"></script></head>`) {
		t.Errorf("no theme script in the head: %s", first)
	}
	if rec := get("/admin/theme-head.js"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "'overfin-panel-theme'") {
		t.Errorf("the theme script signed out: %d %s", rec.Code, rec.Body.String())
	}
}

// The panel's own login is named in the logs by a keyed hash of its
// username, never by the username itself nor by nothing (SECURITY.md rule 54).
func TestLocalLoginLogged(t *testing.T) {
	hash, err := password.Hash("Panel-pass-2026!")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	prov := &provision.Provisioner{LogKey: []byte("k")}
	p := &Panel{Features: &memFeatures{f: config.DefaultFeatures()}, Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		Provisioner:  func() *provision.Provisioner { return prov },
		PanelAccount: func(context.Context) (string, string, bool, error) { return "operator", hash, true, nil }}
	if rec := localSignInTry(p.Handler(), "192.168.1.5:4000", "operator", "Panel-pass-2026!", ""); rec.Code != http.StatusSeeOther {
		t.Fatalf("signing in: %d", rec.Code)
	}
	out := logs.String()
	if !strings.Contains(out, "admin signed in") || !strings.Contains(out, "by="+prov.LogID("panel:operator")) || strings.Contains(out, "operator") {
		t.Errorf("logged:\n%s", out)
	}
}
