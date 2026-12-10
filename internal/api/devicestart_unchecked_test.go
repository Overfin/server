package api_test

import (
	"testing"
)

// Starts sent without their check against scripts cost nothing, so they
// don't use up the address's starts: a screen there still gets a code.
func TestDeviceStartsUncheckedNotCounted(t *testing.T) {
	srv, _ := newServerWith(t, options{managed: true, site: true})
	tv := newBrowser(srv)
	// Past the 10 starts an address has, under its 20 requests a minute.
	for range 12 {
		if c, _ := signinPost(t, tv, srv, "/api/v1/device/start", map[string]any{}); c == 200 || c == 429 {
			t.Fatalf("a start without its check: %d", c)
		}
	}
	if c, got := signinPost(t, tv, srv, "/api/v1/device/start", checked(t, srv, map[string]any{})); c != 200 {
		t.Errorf("a checked start after unchecked ones: %d %v", c, got)
	}
}
