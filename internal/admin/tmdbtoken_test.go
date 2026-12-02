package admin

import (
	"context"
	"strings"
	"testing"
)

// memTMDB is the operator's TMDB token as the panel sees it.
type memTMDB struct{ token string }

func (m *memTMDB) TMDBToken() (bool, bool) { return m.token != "", false }

func (m *memTMDB) SetTMDBToken(_ context.Context, token string) (string, error) {
	if token == "bad" {
		return "", Problem("TMDB refuses that token.")
	}
	m.token = token
	return "ok", nil
}

func TestTMDBToken(t *testing.T) {
	p, b, _, _ := signedInPanel(t)
	k := &memTMDB{}
	p.TMDBTokens = k
	if rec := b.do("PUT", "/admin/api/tmdb-token", `{"token":"bad"}`, nil); rec.Code != 400 || !strings.Contains(rec.Body.String(), "refuses") {
		t.Errorf("refused: %d %s", rec.Code, rec.Body)
	}
	rec := b.do("PUT", "/admin/api/tmdb-token", `{"token":"good"}`, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"token":{"set":true,"inEnv":false}`) || k.token != "good" {
		t.Errorf("set: %d %s", rec.Code, rec.Body)
	}
	if rec := b.do("GET", "/admin/api/ratings", "", nil); strings.Contains(rec.Body.String(), "good") {
		t.Errorf("the token is shown: %s", rec.Body)
	}
}
