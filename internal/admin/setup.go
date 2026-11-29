package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/overfin/server/internal/introskipper"
	"github.com/overfin/server/internal/lang"
	ofmail "github.com/overfin/server/internal/mail"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/theme"
)

// Setup is the first-run setup wizard, served until Overfin is set up, on
// the control panel's listener. One step per screen, each saved as it's
// done, for what's missing: the default language; Overfin's own Jellyfin
// (SECURITY.md rule 110), which it sets up if it's fresh, and otherwise
// shows, then takes only when its administrator hands it over; TMDB's
// token; the panel's own login; and with managed sign-in the first admin.
// It answers private addresses only, never the internet, so nobody else
// can reach it first and claim a fresh install: it asks for no code.
type Setup struct {
	// Language, when set, asks for the default language (a lang.Choices
	// tag), and saves it.
	Language func(ctx context.Context, tag string) error
	// Jellyfin takes one step towards Overfin's Jellyfin, and saves it once
	// it's Overfin's (Done). Its error says what's wrong in plain words, and
	// is shown as is. Nil when Jellyfin is set up already.
	Jellyfin func(ctx context.Context, req JellyfinRequest) (JellyfinAnswer, error)
	// TMDB, when set, offers TMDB's token: it tests and saves one, and says
	// so. The step may be skipped.
	TMDB func(ctx context.Context, token string) (string, error)
	// IntroSkipper, when set, offers to install Intro Skipper on Overfin's
	// Jellyfin, once it has one. The step may be skipped.
	IntroSkipper *introskipper.Installer
	// Seerr, when set, offers to connect Seerr: it tests and saves its
	// address and key, and says what Seerr still misses. The step may be
	// skipped.
	Seerr func(ctx context.Context, url, key string) (string, error)
	// FirstAdmin, when set, asks for the first admin's email and password,
	// and makes them (with the password's hash).
	FirstAdmin func(ctx context.Context, email, passwordHash string) error
	// PanelLogin, when set, asks for the control panel's own login (a
	// username and a password, nothing in common with the site's
	// accounts), and makes it (with the password's hash).
	PanelLogin func(ctx context.Context, username, passwordHash string) error
	// Done runs once the wizard is finished; Overfin then finishes
	// starting.
	Done   func()
	Logger *slog.Logger

	mu    sync.Mutex
	steps []string        // the wizard's steps, fixed on first use
	saved map[string]bool // the steps done
	done  bool
}

// The wizard's steps, in order; those with nothing to ask are left out.
const (
	stepLanguage = "language"
	stepJellyfin = "jellyfin"
	stepTMDB     = "tmdb"
	stepSkipper  = "introskipper"
	stepSeerr    = "seerr"
	stepAdmin    = "admin"
	stepPanel    = "panel"
	stepDone     = "done"
)

// optional are the steps that may be skipped.
var optional = map[string]bool{stepTMDB: true, stepSkipper: true, stepSeerr: true}

// Problem is what's wrong, in plain words for the operator, shown as is.
// Other errors are logged, and the page only says it failed.
type Problem string

func (p Problem) Error() string { return string(p) }

// JellyfinRequest is what the setup page sends about Jellyfin.
type JellyfinRequest struct {
	URL string
	// Username and Password are an administrator's login, for a server
	// Overfin didn't set up: used once, never kept.
	Username, Password string
	// Confirm is the ID of the server the operator saw and confirmed is
	// dedicated to Overfin.
	Confirm string
}

// JellyfinAnswer is where the Jellyfin step stands.
type JellyfinAnswer struct {
	Done    bool           `json:"done"`
	Summary string         `json:"summary,omitempty"`
	Server  JellyfinServer `json:"server"`
	// NeedsLogin: set up by someone else; only its administrator can hand
	// it over.
	NeedsLogin bool `json:"needsLogin,omitempty"`
	// Survey is what it holds, to confirm before it's handed over.
	Survey *JellyfinSurvey `json:"survey,omitempty"`
}

// JellyfinServer is the server found.
type JellyfinServer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// JellyfinSurvey is what a server holds.
type JellyfinSurvey struct {
	Users     []string `json:"users"`
	Libraries int      `json:"libraries"`
}

// Handler serves the setup page, with the control panel's guards: private
// addresses only, same-origin JSON requests.
func (s *Setup) Handler() http.Handler { return privateOnly(s.handler()) }

func (s *Setup) handler() http.Handler {
	mux := http.NewServeMux()
	ui, _ := fs.Sub(uiFiles, "dist")
	files := http.StripPrefix("/admin/", http.FileServerFS(noListing{ui}))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusFound)
	})
	mux.HandleFunc("GET /admin/{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, ui, "setup.html")
	})
	// The page's built script and styles, and the logo.
	mux.Handle("GET /admin/assets/", files)
	mux.Handle("GET /admin/logo.svg", files)
	mux.Handle("GET /admin/theme.css", theme.Handler())
	mux.HandleFunc("GET /admin/api/setup", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		type step struct {
			ID       string `json:"id"`
			Done     bool   `json:"done"`
			Optional bool   `json:"optional,omitempty"`
		}
		var steps []step
		for _, id := range s.stepList() {
			steps = append(steps, step{id, s.saved[id], optional[id]})
		}
		out := map[string]any{"steps": steps, "finished": s.done}
		if s.Language != nil {
			out["languages"] = lang.Choices
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /admin/api/setup/language", s.step(s.language))
	mux.HandleFunc("POST /admin/api/setup/jellyfin", s.step(s.jellyfin))
	mux.HandleFunc("POST /admin/api/setup/tmdb", s.step(s.tmdb))
	mux.HandleFunc("POST /admin/api/setup/introskipper", s.step(s.introSkipper))
	mux.HandleFunc("POST /admin/api/setup/seerr", s.step(s.seerr))
	mux.HandleFunc("POST /admin/api/setup/admin", s.step(s.admin))
	mux.HandleFunc("POST /admin/api/setup/panel", s.step(s.panelLogin))
	mux.HandleFunc("POST /admin/api/setup/finish", s.step(s.finish))
	return sameOrigin(headers(mux))
}

// stepList is the wizard's steps: those with something to ask, fixed on
// first use, so a step stays (done) once saved and Back still shows it.
// Callers hold mu.
func (s *Setup) stepList() []string {
	if s.steps == nil {
		s.steps = nil
		for _, st := range []struct {
			id  string
			ask bool
		}{{stepLanguage, s.Language != nil}, {stepJellyfin, s.Jellyfin != nil},
			{stepTMDB, s.TMDB != nil}, {stepSkipper, s.IntroSkipper != nil}, {stepSeerr, s.Seerr != nil}, {stepPanel, s.PanelLogin != nil}, {stepAdmin, s.FirstAdmin != nil}} {
			if st.ask {
				s.steps = append(s.steps, st.id)
			}
		}
		s.steps = append(s.steps, stepDone)
		s.saved = map[string]bool{}
	}
	return s.steps
}

// step serves one of the wizard's steps, one request at a time (tests take
// a few seconds). The handler gets the request's fields.
func (s *Setup) step(next func(w http.ResponseWriter, r *http.Request, body json.RawMessage)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req map[string]json.RawMessage
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil || json.Unmarshal(body, &req) != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "That request isn't valid."})
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.stepList()
		switch {
		case s.done:
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Overfin is already set up: reload the page."})
			return
		}
		next(w, r, body)
	}
}

// decodeStep reads a step's fields; a "code" is allowed alongside (the
// page still sends an empty one, from when the wizard asked for a code).
func decodeStep(w http.ResponseWriter, body json.RawMessage, v any) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) == nil {
		delete(fields, "code")
		body, _ = json.Marshal(fields)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "That request isn't valid."})
		return false
	}
	return true
}

// unusable answers what's wrong with a step's answer, in plain words.
func unusable(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": msg})
}

// failed answers an error from a step: as is when it's a Problem, else
// logged.
func (s *Setup) failed(w http.ResponseWriter, err error, what string) {
	var plain Problem
	if errors.As(err, &plain) {
		unusable(w, string(plain))
		return
	}
	s.Logger.Error("setup page: "+what+" failed", "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "That failed; Overfin's log says why."})
}

func (s *Setup) language(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var req struct {
		Language string `json:"language"`
	}
	if !decodeStep(w, body, &req) {
		return
	}
	if s.Language == nil {
		http.NotFound(w, r)
		return
	}
	if !lang.Offered(req.Language) {
		unusable(w, "Choose the default language.")
		return
	}
	if err := s.Language(r.Context(), req.Language); err != nil {
		s.failed(w, err, "saving the language")
		return
	}
	s.saved[stepLanguage] = true
	w.WriteHeader(http.StatusNoContent)
}

func (s *Setup) jellyfin(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var req struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
	}
	if !decodeStep(w, body, &req) {
		return
	}
	if s.Jellyfin == nil || s.saved[stepJellyfin] {
		if s.saved[stepJellyfin] {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Overfin has its Jellyfin already."})
			return
		}
		http.NotFound(w, r)
		return
	}
	ans, err := s.Jellyfin(r.Context(), JellyfinRequest{URL: req.URL, Username: strings.TrimSpace(req.Username),
		Password: req.Password, Confirm: req.Confirm})
	if err != nil {
		s.failed(w, err, "Jellyfin's step")
		return
	}
	// Not done: the next thing to ask, an administrator's login or a
	// confirmation of what the server holds.
	if ans.Done {
		s.saved[stepJellyfin] = true
	}
	writeJSON(w, http.StatusOK, ans)
}

func (s *Setup) tmdb(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var req struct {
		Token string `json:"token"`
	}
	if !decodeStep(w, body, &req) {
		return
	}
	if s.TMDB == nil {
		http.NotFound(w, r)
		return
	}
	if strings.TrimSpace(req.Token) == "" {
		unusable(w, "Paste TMDB's token first, or skip this step.")
		return
	}
	summary, err := s.TMDB(r.Context(), req.Token)
	if err != nil {
		s.failed(w, err, "TMDB's step")
		return
	}
	s.saved[stepTMDB] = true
	writeJSON(w, http.StatusOK, map[string]string{"summary": summary})
}

// introSkipper starts Intro Skipper's install when asked, and says where
// it stands; the page asks again until it's done.
func (s *Setup) introSkipper(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var req struct {
		Start bool `json:"start"`
	}
	if !decodeStep(w, body, &req) {
		return
	}
	if s.IntroSkipper == nil {
		http.NotFound(w, r)
		return
	}
	if req.Start {
		if err := s.IntroSkipper.Start(); err != nil {
			unusable(w, err.Error()) // only ever a Problem
			return
		}
	}
	p := s.IntroSkipper.Progress()
	if p.Done {
		s.saved[stepSkipper] = true
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Setup) seerr(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var req struct {
		URL string `json:"url"`
		Key string `json:"key"`
	}
	if !decodeStep(w, body, &req) {
		return
	}
	if s.Seerr == nil {
		http.NotFound(w, r)
		return
	}
	if strings.TrimSpace(req.URL) == "" || strings.TrimSpace(req.Key) == "" {
		unusable(w, "Give Seerr's address and its API key, or skip this step.")
		return
	}
	summary, err := s.Seerr(r.Context(), req.URL, req.Key)
	if err != nil {
		s.failed(w, err, "Seerr's step")
		return
	}
	s.saved[stepSeerr] = true
	writeJSON(w, http.StatusOK, map[string]string{"summary": summary})
}

func (s *Setup) admin(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeStep(w, body, &req) {
		return
	}
	if s.FirstAdmin == nil || s.saved[stepAdmin] {
		if s.saved[stepAdmin] {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "The first admin is made already."})
			return
		}
		http.NotFound(w, r)
		return
	}
	email, ok := ofmail.CleanAddress(req.Email)
	if !ok {
		unusable(w, "The admin's email isn't an email address.")
		return
	}
	// The password rules' defaults: the panel can change them later.
	if lacks := password.DefaultRules.Lacks(req.Password); lacks != "" {
		unusable(w, map[string]string{
			"length":  fmt.Sprintf("The admin's password needs %d to %d characters.", password.MinLength, password.MaxLength),
			"digit":   "The admin's password needs a digit.",
			"special": "The admin's password needs a special character.",
		}[lacks])
		return
	}
	hash, err := password.Hash(req.Password)
	if err != nil {
		unusable(w, fmt.Sprintf("The admin's password needs %d to %d characters.", password.MinLength, password.MaxLength))
		return
	}
	if err := s.FirstAdmin(r.Context(), email, hash); err != nil {
		s.failed(w, err, "making the first admin")
		return
	}
	s.Logger.Info("setup page: the first admin is made")
	s.saved[stepAdmin] = true
	w.WriteHeader(http.StatusNoContent)
}

// panelLogin makes the control panel's own login.
func (s *Setup) panelLogin(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeStep(w, body, &req) {
		return
	}
	if s.PanelLogin == nil {
		http.NotFound(w, r)
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || len(username) > 64 || strings.ContainsAny(username, "\r\n\t") {
		unusable(w, "The control panel's username: 1 to 64 characters, on one line.")
		return
	}
	if lacks := password.DefaultRules.Lacks(req.Password); lacks != "" {
		unusable(w, map[string]string{
			"length":  fmt.Sprintf("The control panel's password needs %d to %d characters.", password.MinLength, password.MaxLength),
			"digit":   "The control panel's password needs a digit.",
			"special": "The control panel's password needs a special character.",
		}[lacks])
		return
	}
	hash, err := password.Hash(req.Password)
	if err != nil {
		unusable(w, fmt.Sprintf("The control panel's password needs %d to %d characters.", password.MinLength, password.MaxLength))
		return
	}
	if err := s.PanelLogin(r.Context(), username, hash); err != nil {
		s.failed(w, err, "making the control panel's login")
		return
	}
	s.Logger.Info("setup page: the control panel's login is made")
	s.saved[stepPanel] = true
	w.WriteHeader(http.StatusNoContent)
}

// finish ends the wizard once every step that can't be skipped is done.
func (s *Setup) finish(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	if !decodeStep(w, body, &struct{}{}) {
		return
	}
	if s.IntroSkipper != nil && s.IntroSkipper.Progress().Running {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "Intro Skipper is still being installed.", "step": stepSkipper})
		return
	}
	for _, id := range s.steps {
		if id != stepDone && !optional[id] && !s.saved[id] {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "A step isn't done yet.", "step": id})
			return
		}
	}
	s.done = true
	if s.Done != nil {
		s.Done()
	}
	w.WriteHeader(http.StatusNoContent)
}
