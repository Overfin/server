package api_test

import (
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// The sign-in page's brand: Overfin's banner, also for an operator's brand
// without a banner of its own, and then no "Powered by"; theirs once
// uploaded, with "Powered by Overfin".
func TestSignInPageBanner(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{managed: true, store: &st})
	b := newBrowser(srv)
	// What the page's header shows, "Powered by" aside.
	brand := func(body string) string {
		_, after, _ := strings.Cut(body, `<div class="brand">`)
		head, _, _ := strings.Cut(after, "</div>")
		return head
	}
	overfins := func(body string) bool { return strings.Contains(brand(body), `class="overfin-banner"`) }
	if _, body := openPage(t, b, srv, "/signin"); !overfins(body) {
		t.Errorf("Overfin's brand: %s", body)
	}
	ctx := t.Context()
	st.SetBranding(ctx, true, "Riverside")
	if _, body := openPage(t, b, srv, "/signin"); !overfins(body) || strings.Contains(body, `class="powered"`) {
		t.Errorf("on, without a banner: %s", body)
	}
	st.SetBrandingFile(ctx, "banner-dark", "image/png", []byte("png"), time.Unix(1_800_000_000, 0))
	if _, body := openPage(t, b, srv, "/signin"); overfins(body) || !strings.Contains(brand(body), `<img class="banner" src="/api/v1/branding/banner-dark?v=1800000000" alt="Riverside">`) ||
		!strings.Contains(body, `class="powered"`) {
		t.Errorf("on, with a banner: %s", body)
	}
}
