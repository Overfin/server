package api_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

func exportBody(t *testing.T, srvURL string, do func(*http.Request) (*http.Response, error)) string {
	t.Helper()
	req, _ := http.NewRequest("POST", srvURL+"/api/v1/me/export", strings.NewReader("{}"))
	req.Header.Set("Remote-User", subject)
	req.Header.Set("Content-Type", "application/json")
	res, err := do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("export: %d %s", res.StatusCode, b)
	}
	return string(b)
}

// Rule 58 lists "films and series it said it's not interested in" among a
// profile's data; rule 75 puts what Overfin holds about a profile in its
// download, which left them out.
func TestExportHasNotInterested(t *testing.T) {
	idp := newFakeIdP(t)
	var st *store.Store
	srv, _ := newServerWith(t, options{provider: idp.provider(), store: &st})
	stepUp(t, srv, idp, subject, time.Now())
	owner := ownerID(t, srv)
	if err := st.SetNotInterested(context.Background(), owner, "movie/tmdb/4242", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	body := exportBody(t, srv.URL, client(srv, subject).Do)
	if !strings.Contains(body, "movie/tmdb/4242") {
		t.Errorf("the export lacks the title the profile said it's not interested in: %s", body)
	}
}
