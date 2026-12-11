package admin

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// The panel's tests name it as httptest does.
func init() { testHosts = []string{"example.com"} }

// Only names no web page can point at the panel are answered: a page
// rebinding its own name to the server's address is refused (DNS
// rebinding), over plain HTTP; HTTPS's certificate refuses it already.
func TestOwnHost(t *testing.T) {
	name, _ := os.Hostname()
	for host, want := range map[string]bool{
		"192.168.1.20:8081": true, "[fd00::1]:8081": true, "localhost:8081": true, "LOCALHOST.": true,
		name + ":8081": name != "", "attacker.example:8081": false, "attacker.example": false, "": false,
		"192.168.1.20.nip.io:8081": false,
	} {
		r := httptest.NewRequest("GET", "/admin/", nil)
		r.Host = host
		if got := ownHost(r); got != want {
			t.Errorf("%q: %v, want %v", host, got, want)
		}
	}
	r := httptest.NewRequest("GET", "/admin/", nil)
	r.Host, r.TLS = "panel.example.lan", &tls.ConnectionState{}
	defer func() {
		// The apps' API takes keys, not cookies: any name.
		rec := httptest.NewRecorder()
		app := httptest.NewRequest("GET", "/apps/v1/server", nil)
		app.Host, app.RemoteAddr = "server.lan:8081", "192.168.1.20:5000"
		pagesOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })).ServeHTTP(rec, app)
		if rec.Code != 204 {
			t.Errorf("the apps' API by name: %d", rec.Code)
		}
	}()
	if !ownHost(r) {
		t.Error("a name over HTTPS refused")
	}
}
