package admin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/overfin/server/internal/password"
)

// newSetup is a setup page with a language step: fr-CA is refused with a
// plain problem, de-DE fails, any other language offered is saved.
func newSetup() (*Setup, *[]string) {
	var saved []string
	s := &Setup{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Language: func(_ context.Context, tag string) error {
			switch tag {
			case "fr-CA":
				return Problem("That language can't be the default here.")
			case "de-DE":
				return errors.New("disk full")
			}
			saved = append(saved, tag)
			return nil
		}}
	return s, &saved
}

func post(h http.Handler, peer, step, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/admin/api/setup/"+step, strings.NewReader(body))
	req.RemoteAddr = peer
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(h http.Handler, peer string) string {
	req := httptest.NewRequest("GET", "/admin/api/setup", nil)
	req.RemoteAddr = peer
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String()
}

const local = "127.0.0.1:50000"

func TestSetup(t *testing.T) {
	s, saved := newSetup()
	done := 0
	s.Done = func() { done++ }
	h := s.Handler()

	// The page itself, on a private address only.
	for peer, want := range map[string]int{local: http.StatusOK, "203.0.113.5:4000": http.StatusNotFound} {
		req := httptest.NewRequest("GET", "/admin/", nil)
		req.RemoteAddr = peer
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("GET /admin/ from %s: %d", peer, rec.Code)
		}
	}
	if rec := post(h, "203.0.113.5:4000", "language", `{"language":"en-US"}`); rec.Code != http.StatusNotFound {
		t.Errorf("from the internet: %d", rec.Code)
	}
	if got := get(h, local); !strings.Contains(got, `"steps":[{"id":"language","done":false},{"id":"done","done":false}]`) {
		t.Errorf("steps: %s", got)
	}
	// A field the step doesn't take (the setup code there was) is refused.
	if rec := post(h, local, "language", `{"code":"K7QM-2XRP","language":"en-US"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("with a code: %d", rec.Code)
	}

	// A plain problem is shown as it is; any other failure isn't, and
	// nothing is saved.
	rec := post(h, local, "language", `{"language":"fr-CA"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "can't be the default") {
		t.Errorf("refused: %d %s", rec.Code, rec.Body)
	}
	rec = post(h, local, "language", `{"language":"de-DE"}`)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "disk") {
		t.Errorf("failing: %d %s", rec.Code, rec.Body)
	}
	// Not finished before the language is chosen.
	if rec := post(h, local, "finish", `{}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"step":"language"`) || done != 0 {
		t.Errorf("finished early: %d %s", rec.Code, rec.Body)
	}
	if len(*saved) != 0 {
		t.Fatalf("saved too early: %v", *saved)
	}

	if rec := post(h, local, "language", `{"language":"en-US"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("a language: %d %s", rec.Code, rec.Body)
	}
	if len(*saved) != 1 || (*saved)[0] != "en-US" {
		t.Errorf("saved: %v", *saved)
	}
	// Done, it stays in the steps.
	if got := get(h, local); !strings.Contains(got, `{"id":"language","done":true}`) {
		t.Errorf("steps after the language: %s", got)
	}
	if rec := post(h, local, "finish", `{}`); rec.Code != http.StatusNoContent || done != 1 {
		t.Fatalf("finish: %d %s", rec.Code, rec.Body)
	}
	// Once set up, the page saves nothing more.
	if rec := post(h, local, "language", `{"language":"en-US"}`); rec.Code != http.StatusConflict {
		t.Errorf("after setup: %d", rec.Code)
	}
}

// With managed sign-in, the page also makes the first admin.
func TestSetupFirstAdmin(t *testing.T) {
	s, _ := newSetup()
	var admins []string
	fail := true
	s.FirstAdmin = func(_ context.Context, email, hash string) error {
		if fail {
			return errors.New("disk full")
		}
		admins = append(admins, email+" "+hash[:13])
		return nil
	}
	h := s.Handler()

	if got := get(h, local); !strings.Contains(got, `{"id":"admin","done":false}`) {
		t.Errorf("what it asks: %s", got)
	}
	for body, want := range map[string]string{
		`{"email":"not an email","password":"long enough pw"}`:    "isn't an email",
		`{"email":"ann@example.org","password":"long enough pw"}`: "digit",
		`{"email":"ann@example.org","password":"short"}`:          "10 to 256",
	} {
		if rec := post(h, local, "admin", body); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	good := `{"email":"ann@example.org","password":"long enough pw 1"}`
	if rec := post(h, local, "admin", good); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "disk") {
		t.Fatalf("admin failing: %d %s", rec.Code, rec.Body)
	}
	fail = false
	if rec := post(h, local, "admin", good); rec.Code != http.StatusNoContent {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body)
	}
	if len(admins) != 1 || admins[0] != "ann@example.org pbkdf2-sha256" {
		t.Errorf("admins %v", admins)
	}
	if rec := post(h, local, "admin", good); rec.Code != http.StatusConflict || len(admins) != 1 {
		t.Errorf("twice: %d, admins %v", rec.Code, admins)
	}
}

// On a fresh server, the wizard asks the default language too.
func TestSetupLanguage(t *testing.T) {
	s, _ := newSetup()
	var language string
	s.Language = func(_ context.Context, tag string) error { language = tag; return nil }
	h := s.Handler()
	if got := get(h, local); !strings.Contains(got, `"tag":"fr-CA"`) || !strings.Contains(got, `{"id":"language","done":false}`) {
		t.Errorf("what it asks: %s", got)
	}
	if rec := post(h, local, "language", `{"language":"xx-YY"}`); rec.Code != 422 || language != "" {
		t.Errorf("no language: %d, language %q", rec.Code, language)
	}
	if rec := post(h, local, "language", `{"language":"fr-CA"}`); rec.Code != 204 || language != "fr-CA" {
		t.Errorf("with one: %d %s, language %q", rec.Code, rec.Body, language)
	}
}

// TMDB's token may be given, tested by TMDB, or skipped.
func TestSetupTMDB(t *testing.T) {
	s, _ := newSetup()
	var key string
	s.TMDB = func(_ context.Context, k string) (string, error) {
		if k != "good" {
			return "", Problem("TMDB refuses that token.")
		}
		key = k
		return "TMDB takes the token.", nil
	}
	done := 0
	s.Done = func() { done++ }
	h := s.Handler()
	if got := get(h, local); !strings.Contains(got, `{"id":"tmdb","done":false,"optional":true}`) {
		t.Errorf("what it asks: %s", got)
	}
	for body, want := range map[string]string{`{"token":" "}`: "Paste", `{"token":"bad"}`: "refuses"} {
		if rec := post(h, local, "tmdb", body); rec.Code != 422 || !strings.Contains(rec.Body.String(), want) || key != "" {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := post(h, local, "tmdb", `{"token":"good"}`); rec.Code != 200 || key != "good" {
		t.Errorf("good: %d %s", rec.Code, rec.Body)
	}
	// Skipped or not, it doesn't hold the wizard back.
	post(h, local, "language", `{"language":"en-US"}`)
	if rec := post(h, local, "finish", `{}`); rec.Code != 204 || done != 1 {
		t.Errorf("finish: %d %s", rec.Code, rec.Body)
	}
}

// No code (the wizard answers private addresses only), and the control
// panel's own login is a step.
func TestSetupPanelLogin(t *testing.T) {
	var made [2]string
	s := &Setup{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		PanelLogin: func(_ context.Context, user, hash string) error { made = [2]string{user, hash}; return nil }}
	h := s.Handler()
	steps := get(h, local)
	if strings.Contains(steps, `"id":"code"`) || !strings.Contains(steps, `"id":"panel"`) {
		t.Fatalf("steps: %s", steps)
	}
	if rec := post(h, local, "panel", `{"username":"operator","password":"short"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a weak password: %d", rec.Code)
	}
	if rec := post(h, local, "panel", `{"username":"","password":"Panel-pass-2026!"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("no username: %d", rec.Code)
	}
	if rec := post(h, local, "panel", `{"username":"operator","password":"Panel-pass-2026!"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("the panel's login: %d %s", rec.Code, rec.Body.String())
	}
	if made[0] != "operator" || !password.Check(made[1], "Panel-pass-2026!") {
		t.Errorf("saved %q", made[0])
	}
	// The internet still can't reach it.
	if rec := post(h, "203.0.113.9:1", "panel", `{"username":"x","password":"Panel-pass-2026!"}`); rec.Code != http.StatusNotFound {
		t.Errorf("from a public address: %d", rec.Code)
	}
	// Made once: a second save, a stranger's, changes nothing.
	if rec := post(h, local, "panel", `{"username":"stranger","password":"Panel-pass-2026!"}`); rec.Code != http.StatusConflict || made[0] != "operator" {
		t.Errorf("a second save: %d, login %q", rec.Code, made[0])
	}
}

// A web page on the LAN rebinding its own name to the server's address
// (DNS rebinding) is refused: its requests come from a private address,
// same-origin, but name the page's host.
func TestSetupRefusesRebinding(t *testing.T) {
	made := ""
	s := &Setup{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		PanelLogin: func(_ context.Context, user, hash string) error { made = user; return nil }}
	req := httptest.NewRequest("POST", "/admin/api/setup/panel", strings.NewReader(`{"username":"attacker","password":"Panel-pass-2026!"}`))
	req.RemoteAddr, req.Host = "192.168.1.20:50000", "attacker.example:8081"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest || made != "" {
		t.Errorf("a rebound name: %d, login %q", rec.Code, made)
	}
}
