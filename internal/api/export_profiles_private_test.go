package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

// The owner's download holds the kids profiles whole, and of another
// standard profile only its limits and preferences: what a partner
// watched, wished or chose is theirs (SECURITY.md rules 59, 73).
func TestOwnerExportKeepsOtherProfilesPrivate(t *testing.T) {
	idp := newFakeIdP(t)
	var st *store.Store
	srv, _ := newServerWith(t, options{provider: idp.provider(), store: &st})
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	partner := between(body, `"id":"`, `"`)
	_, body = post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":8}`)
	kid := between(body, `"id":"`, `"`)
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner, `{"kidsTitles":false}`); code != 200 {
		t.Fatalf("partner's settings: %d %s", code, body)
	}
	ctx := context.Background()
	at := time.Date(2026, 11, 20, 20, 0, 0, 0, time.UTC)
	st.RecordPlay(ctx, partner, "movie/tmdb/11111", "", 60_000, false, at)
	st.SetTitleAudio(ctx, partner, "movie/tmdb/22222", "de")
	if err := st.AddWish(ctx, partner, "movie/tmdb/33333"); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, kid, "movie/tmdb/44444", "", 60_000, false, at)

	stepUp(t, srv, idp, subject, time.Now())
	code, body := post(t, srv, "/api/v1/me/export", `{}`)
	if code != 200 {
		t.Fatalf("export: %d %s", code, body)
	}
	for _, private := range []string{"11111", "22222", "33333"} {
		if strings.Contains(body, private) {
			t.Errorf("the partner's activity (%s) is in the owner's download: %s", private, body)
		}
	}
	for _, want := range []string{`"name":"Partner"`, `"kidsTitles":false`, `"name":"Kid"`, `"title":"movie/tmdb/44444"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the owner's download lacks %s: %s", want, body)
		}
	}
}
