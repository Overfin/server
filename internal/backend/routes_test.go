package backend

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// What the backend answers its gateway: its version; a stream of zeros
// of the length asked, 1 byte to 10 GiB, for the link's speed; nothing
// else, and only GETs.
func TestLinkRoutes(t *testing.T) {
	srv := httptest.NewServer(Routes())
	defer srv.Close()
	get := func(path string) (int, []byte, http.Header) {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header
	}
	code, body, _ := get("/link/v1/status")
	var status struct{ Version string }
	if json.Unmarshal(body, &status); code != 200 || status.Version != Version {
		t.Errorf("status: %d %s", code, body)
	}
	code, body, h := get("/link/v1/speed?bytes=200000")
	if code != 200 || len(body) != 200000 || h.Get("Content-Length") != "200000" || h.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("speed: %d %d %v", code, len(body), h)
	}
	for _, q := range []string{"", "bytes=0", "bytes=-1", "bytes=x", "bytes=10737418241"} {
		if code, _, _ := get("/link/v1/speed?" + q); code != 400 {
			t.Errorf("speed %q: %d", q, code)
		}
	}
	if code, _, _ := get("/link/v1/other"); code != 404 {
		t.Errorf("another route: %d", code)
	}
	res, _ := http.Post(srv.URL+"/link/v1/status", "text/plain", nil)
	if res.StatusCode != 405 {
		t.Errorf("a POST: %d", res.StatusCode)
	}
}
