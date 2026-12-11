package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/overfin/server/internal/cookie"
	"github.com/overfin/server/internal/problem"
)

// Batch (POST /api/v1/batch) answers several of the API's GET requests in
// one: an app's home page, say, with each row its own request. Each runs
// as it would alone, through the same routes, checks and limits, for the
// same caller; the app chooses which, so no one's layout is imposed.

// maxBatch is how many requests one batch may hold.
const maxBatch = 20

// batchParallel is how many of a batch's requests run at the same time.
const batchParallel = 6

// maxBatchBody bounds a batch's body: 20 targets fit many times over.
const maxBatchBody = 64 << 10

// maxBatchAnswer bounds each answer a batch holds in memory: far above
// any listing's.
const maxBatchAnswer = 4 << 20

// cappedRecorder records an answer up to maxBatchAnswer; past it, the
// rest is dropped and over says so.
type cappedRecorder struct {
	*httptest.ResponseRecorder
	over bool
}

func (c *cappedRecorder) Write(b []byte) (int, error) {
	if c.over || c.Body.Len()+len(b) > maxBatchAnswer {
		c.over = true
		return 0, errBatchAnswer
	}
	return c.ResponseRecorder.Write(b)
}

// WriteString goes through Write: the recorder's own would skip the cap.
func (c *cappedRecorder) WriteString(s string) (int, error) {
	return c.Write([]byte(s))
}

var errBatchAnswer = errors.New("server: a batch's answer too large")

// notBatched are the GET routes a batch refuses: they answer with media or
// redirects, not JSON, or start a login (a cookie a batch would pass on).
var notBatched = []string{"/api/v1/images/", "/api/v1/stream/", "/api/v1/auth/",
	"/api/v1/login", "/api/v1/step-up", "/api/v1/gate"}

type batchAnswer struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// batchable says whether a batch may hold a request for target (a path
// with its query), and returns it parsed.
func batchable(target string) (*url.URL, bool) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Fragment != "" ||
		!strings.HasPrefix(u.Path, "/api/v1/") || path.Clean(u.Path) != u.Path || u.Path == "/api/v1/batch" {
		return nil, false
	}
	// What the gateway refuses in a path (rule 124), which a batch's
	// targets, in its body, never pass: an escaped slash or backslash, a
	// backslash, a control character.
	if e := strings.ToLower(u.EscapedPath()); strings.Contains(e, "%2f") || strings.Contains(e, "%5c") ||
		strings.ContainsFunc(u.Path, func(c rune) bool { return c == '\\' || c < 0x20 || c == 0x7f }) {
		return nil, false
	}
	for _, p := range notBatched {
		if strings.HasPrefix(u.Path, p) {
			return nil, false
		}
	}
	return u, true
}

// batch runs each request through api, as the caller, and answers with
// each one's status and JSON body, in the order asked. Cookies the
// requests set are passed on.
func batch(api http.Handler, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Requests []string `json:"requests"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBatchBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || len(body.Requests) == 0 || len(body.Requests) > maxBatch {
			if _, big := errors.AsType[*http.MaxBytesError](err); big {
				p := problem.New(problem.InvalidRequest, "a batch's body is at most 64 KiB")
				p.Status = http.StatusRequestEntityTooLarge
				problem.Write(w, p)
				return
			}
			problem.Send(w, problem.InvalidRequest, "")
			return
		}
		targets := make([]*url.URL, len(body.Requests))
		for i, t := range body.Requests {
			u, ok := batchable(t)
			if !ok {
				problem.Send(w, problem.InvalidRequest, "not a request a batch can hold: "+strings.ReplaceAll(t, "\n", ""))
				return
			}
			targets[i] = u
		}
		answers := make([]batchAnswer, len(targets))
		// The requests share the cookies they set: the first to find no
		// session makes one, the others use it (one session per batch,
		// not one each), and a request that failed still passes its own on.
		ctx := cookie.Shared(r.Context())
		slots := make(chan struct{}, batchParallel)
		var wg sync.WaitGroup
		for i, u := range targets {
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer func() { <-slots; wg.Done() }()
				// A crash in one answer is that answer's 500, as a request
				// on its own (recoverPanics): in this goroutine, nothing
				// else would catch it, and the process would end.
				defer func() {
					if v := recover(); v != nil {
						logger.Error("panic", "value", v, "route", "batch")
						answers[i] = batchAnswer{Status: http.StatusInternalServerError}
					}
				}()
				sub := r.Clone(ctx)
				sub.Method, sub.URL, sub.RequestURI = http.MethodGet, u, u.RequestURI()
				sub.Body, sub.ContentLength = http.NoBody, 0
				sub.Header.Del("Content-Type")
				rec := &cappedRecorder{ResponseRecorder: httptest.NewRecorder()}
				api.ServeHTTP(rec, sub)
				answers[i].Status = rec.Code
				if rec.over {
					// Larger than any answer a batch is for: not held.
					answers[i].Status = http.StatusInsufficientStorage
					return
				}
				if mt, _, _ := mime.ParseMediaType(rec.Header().Get("Content-Type")); (mt == "application/json" ||
					mt == "application/problem+json") && json.Valid(rec.Body.Bytes()) {
					answers[i].Body = rec.Body.Bytes()
				}
			}()
		}
		wg.Wait()
		for _, c := range cookie.Kept(ctx) {
			w.Header().Add("Set-Cookie", c)
		}
		writeJSON(w, http.StatusOK, map[string]any{"responses": answers})
	}
}
