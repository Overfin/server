package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A crash in one of a batch's answers is that answer's 500, as on its
// own; before, it ran outside recoverPanics, and the process ended.
func TestBatchPanicIsItsAnswer(t *testing.T) {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	api.HandleFunc("GET /api/v1/small", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true}`))
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/batch", strings.NewReader(`{"requests":["/api/v1/boom","/api/v1/small"]}`))
	batch(api, slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
	var out struct {
		Responses []struct {
			Status int `json:"status"`
		} `json:"responses"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	if len(out.Responses) != 2 || out.Responses[0].Status != 500 || out.Responses[1].Status != 200 {
		t.Errorf("answers: %+v", out.Responses)
	}
}
