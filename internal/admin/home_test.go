package admin

import (
	"context"
	"strings"
	"testing"
)

func TestHome(t *testing.T) {
	p, b, _, _ := signedInPanel(t)
	if rec := b.do("GET", "/admin/api/home", "", nil); rec.Code != 200 || rec.Body.String() != `{"missingTitles":false}`+"\n" {
		t.Errorf("before: %d %s", rec.Code, rec.Body)
	}
	if rec := b.do("PUT", "/admin/api/home", `{"missingTitles":true,"other":1}`, nil); rec.Code != 400 {
		t.Errorf("unknown field: %d", rec.Code)
	}
	if rec := b.do("PUT", "/admin/api/home", `{"missingTitles":true}`, nil); rec.Code != 200 || rec.Body.String() != `{"missingTitles":true}`+"\n" {
		t.Errorf("on: %d %s", rec.Code, rec.Body)
	}
	if on, err := p.Store.HomeMissing(context.Background()); err != nil || !on {
		t.Errorf("stored: %v %v", on, err)
	}
}

// A failure inside is the panel's one internal error, as every other.
func TestHomeFailure(t *testing.T) {
	p, b, _, _ := signedInPanel(t)
	p.Store.Close()
	rec := b.do("GET", "/admin/api/home", "", nil)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), `"type":"internal-error"`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestTitlePages(t *testing.T) {
	p, b, _, _ := signedInPanel(t)
	if rec := b.do("GET", "/admin/api/title-pages", "", nil); rec.Code != 200 || rec.Body.String() != `{"availability":true}`+"\n" {
		t.Errorf("before: %d %s", rec.Code, rec.Body)
	}
	if rec := b.do("PUT", "/admin/api/title-pages", `{"availability":false,"other":1}`, nil); rec.Code != 400 {
		t.Errorf("unknown field: %d", rec.Code)
	}
	if rec := b.do("PUT", "/admin/api/title-pages", `{"availability":false}`, nil); rec.Code != 200 || rec.Body.String() != `{"availability":false}`+"\n" {
		t.Errorf("off: %d %s", rec.Code, rec.Body)
	}
	if on, err := p.Store.TitleAvailability(context.Background()); err != nil || on {
		t.Errorf("stored: %v %v", on, err)
	}
}
