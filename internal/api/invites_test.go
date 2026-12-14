package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/overfin/server/internal/feature"
	"github.com/overfin/server/internal/invites"
	"github.com/overfin/server/internal/store"
)

// The invites module: a link from the panel opens the way to an account,
// once, and accounts are only by invitation.
func TestInvites(t *testing.T) {
	var tmpl string
	panel := http.NewServeMux()
	srv, _ := newServerWith(t, options{modules: []feature.Feature{invites.Feature{}}, template: &tmpl, admin: panel, migration: true,
		settings: map[string]map[string]string{"invites": {"required": "on"}}})
	admin := func(method, path string, body any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(method, "/admin/api/modules/invites"+path, bytes.NewReader(b)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	// as asks as someone, with an invitation cookie when given one.
	as := func(who, method, path, body string, cookie *http.Cookie) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Remote-User", who)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := client(srv, who).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	// open follows an invitation link, as someone not logged in yet.
	open := func(link string) (*http.Response, string) {
		return openInvitation(t, srv, link)
	}

	// Without an invitation, no account.
	if code, body := as("stranger", "POST", "/api/v1/me", "{}", nil); code != 403 || !strings.Contains(body, "invitation-required") {
		t.Errorf("no invitation: %d %s", code, body)
	}
	// Bringing a previous account over needs none: it's proof enough.
	if code, body := as("oldtimer", "POST", "/api/v1/me/claim", `{"username":"old","password":"pw"}`, nil); code != 201 {
		t.Errorf("claim without an invitation: %d %s", code, body)
	}

	if code, out := admin("POST", "/templates", map[string]any{"name": "Friends", "accountTemplate": "nope",
		"accessDays": 30, "validDays": 7, "maxUses": 1}); code != 400 {
		t.Errorf("unknown account template: %d %v", code, out)
	}
	code, it := admin("POST", "/templates", map[string]any{"name": "Friends", "accountTemplate": tmpl,
		"accessDays": 30, "validDays": 7, "maxUses": 1})
	if code != 200 {
		t.Fatalf("invite template: %d %v", code, it)
	}
	code, made := admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Bob"})
	full, _ := made["link"].(string)
	link := strings.TrimPrefix(full, "https://media.example.org")
	if code != 200 || !strings.HasPrefix(full, "https://media.example.org/invite/") {
		t.Fatalf("invitation: %d %v", code, made)
	}

	// The link's page says so, leaves a cookie and leads to the site.
	res, page := open(link)
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "__Host-overfin-invite" {
			cookie = c
		}
	}
	if res.StatusCode != 200 || continueTo(page) != "/" || !strings.Contains(page, "invited to join") ||
		cookie == nil || !cookie.HttpOnly || !cookie.Secure {
		t.Fatalf("opening the link: %d %v\n%s", res.StatusCode, res.Header, page)
	}
	if res, page := open("/invite/AAAAAAAAAAAAAAAAAAAAAA"); res.StatusCode != 200 || !strings.Contains(page, "isn&#39;t valid") ||
		len(res.Cookies()) != 0 {
		t.Errorf("a made-up code: %d %s", res.StatusCode, page)
	}

	if code, body := as("bob", "POST", "/api/v1/me", "{}", cookie); code != 201 {
		t.Fatalf("with the invitation: %d %s", code, body)
	}
	// Used once: it works for nobody else, and its link no longer opens.
	if code, body := as("eve", "POST", "/api/v1/me", "{}", cookie); code != 403 || !strings.Contains(body, "invitation-required") {
		t.Errorf("reusing it: %d %s", code, body)
	}
	if _, page := open(link); !strings.Contains(page, "isn&#39;t valid") {
		t.Errorf("used link: %s", page)
	}
	_, list := admin("GET", "/invites", nil)
	items, _ := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["uses"] != 1.0 || items[0].(map[string]any)["label"] != "Bob" {
		t.Errorf("invitations: %v", list)
	}
}

// With an identity provider that makes sign-up links, an invitation leads
// there: the same link each time, for the uses left until it expires; once
// it's used up, to the site.
func TestInviteSignUpLinks(t *testing.T) {
	type call struct {
		previous string
		uses     int
		days     int
	}
	var calls []call
	usedUp := false
	signUp := func(_ context.Context, previous string, uses int, until time.Time) (string, string, error) {
		calls = append(calls, call{previous, uses, int(time.Until(until).Hours()+1) / 24})
		switch {
		case previous == "":
			return "https://auth.example.org/st/tok1", "t1", nil
		case usedUp:
			return "", previous, nil
		}
		return "https://auth.example.org/st/tok1", previous, nil
	}
	var tmpl string
	panel := http.NewServeMux()
	var dropped []string
	links := &fakeSignUps{link: signUp, drop: func(_ context.Context, id string) error { dropped = append(dropped, id); return nil }}
	srv, _ := newServerWith(t, options{modules: []feature.Feature{invites.Feature{}}, template: &tmpl, admin: panel, signUps: links})
	admin := func(method, path string, body any) map[string]any {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(method, "/admin/api/modules/invites"+path, bytes.NewReader(b)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	it := admin("POST", "/templates", map[string]any{"name": "Family", "accountTemplate": tmpl,
		"accessDays": 0, "validDays": 10, "maxUses": 3})
	made := admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Them"})
	full, _ := made["link"].(string)
	inv, _ := made["invite"].(map[string]any)["id"].(string)
	link := strings.TrimPrefix(full, "https://media.example.org")
	open := func() string {
		_, page := openInvitation(t, srv, link)
		return continueTo(page)
	}
	if to := open(); to != "https://auth.example.org/st/tok1" {
		t.Errorf("first opening: to %q", to)
	}
	if to := open(); to != "https://auth.example.org/st/tok1" {
		t.Errorf("second opening: to %q", to)
	}
	usedUp = true
	if to := open(); to != "/" {
		t.Errorf("used up: to %q", to)
	}
	want := []call{{"", 3, 10}, {"t1", 3, 10}, {"t1", 3, 10}}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Errorf("calls %v, want %v", calls, want)
	}

	// Deleted, its link at the provider goes first; the provider refusing,
	// the invitation stays.
	links.fail = true
	rec := httptest.NewRecorder()
	panel.ServeHTTP(rec, httptest.NewRequest("DELETE", "/admin/api/modules/invites/invites/"+inv, nil))
	if rec.Code < 400 {
		t.Errorf("deleted while its link couldn't be: %d", rec.Code)
	}
	links.fail = false
	rec = httptest.NewRecorder()
	panel.ServeHTTP(rec, httptest.NewRequest("DELETE", "/admin/api/modules/invites/invites/"+inv, nil))
	if rec.Code != http.StatusNoContent || fmt.Sprint(dropped) != "[t1]" {
		t.Errorf("deleting: %d, dropped %v", rec.Code, dropped)
	}
}

// fakeSignUps are an identity provider's sign-up links, for tests.
type fakeSignUps struct {
	link func(ctx context.Context, previous string, uses int, until time.Time) (string, string, error)
	drop func(ctx context.Context, id string) error
	fail bool
}

func (f *fakeSignUps) Link(ctx context.Context, previous string, uses int, until time.Time) (string, string, error) {
	return f.link(ctx, previous, uses, until)
}

func (f *fakeSignUps) Drop(ctx context.Context, id string) error {
	if f.fail {
		return errors.New("the provider is out of reach")
	}
	return f.drop(ctx, id)
}

// With accounts only by invitation, the site's admins still get theirs.
func TestInvitesAdminsNeedNone(t *testing.T) {
	srv, _ := newServerWith(t, options{modules: []feature.Feature{invites.Feature{}}, adminGroup: "site-admins",
		settings: map[string]map[string]string{"invites": {"required": "on"}}})
	as := func(who, groups string) (int, string) {
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1/me", strings.NewReader("{}"))
		req.Header.Set("Remote-User", who)
		req.Header.Set("Remote-Groups", groups)
		req.Header.Set("Content-Type", "application/json")
		res, err := client(srv, who).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := as("someone", "friends"); code != 403 || !strings.Contains(body, "invitation-required") {
		t.Errorf("not an admin: %d %s", code, body)
	}
	if code, body := as("boss", "friends|site-admins"); code != 201 {
		t.Errorf("an admin: %d %s", code, body)
	}
}

// openInvitation opens an invitation's link, as someone not signed in
// yet, in English: its answer and its page.
func openInvitation(t *testing.T, srv *httptest.Server, link string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+link, nil)
	req.Header.Set("Accept-Language", "en")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// continueTo is where an invitation's page leads on.
func continueTo(page string) string {
	_, after, ok := strings.Cut(page, `<a class="button primary" href="`)
	if !ok {
		return ""
	}
	to, _, _ := strings.Cut(after, `"`)
	return strings.ReplaceAll(to, "&amp;", "&")
}

// An invitation whose account template was deleted since gives no account,
// even with invitations optional: on Default, it would have none of the limits
// or the end of access it was made with. And no new link is made from it.
func TestInviteOfADeletedTemplate(t *testing.T) {
	var st *store.Store
	panel := http.NewServeMux()
	srv, _ := newServerWith(t, options{modules: []feature.Feature{invites.Feature{}}, store: &st, admin: panel})
	ctx := context.Background()
	admin := func(method, path string, body any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(method, "/admin/api/modules/invites"+path, bytes.NewReader(b)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	limited, err := st.CreateTemplate(ctx, store.Template{Name: "Limited", MaxStreams: 1, MaxProfiles: 1})
	if err != nil {
		t.Fatal(err)
	}
	code, it := admin("POST", "/templates", map[string]any{"name": "Short", "accountTemplate": limited.ID, "accessDays": 7, "validDays": 7, "maxUses": 5})
	if code != 200 {
		t.Fatalf("invite template: %d %v", code, it)
	}
	code, made := admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Bob"})
	if code != 200 {
		t.Fatalf("invitation: %d %v", code, made)
	}
	res, _ := openInvitation(t, srv, strings.TrimPrefix(made["link"].(string), "https://media.example.org"))
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "__Host-overfin-invite" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no invitation cookie")
	}
	if err := st.DeleteTemplate(ctx, limited.ID); err != nil {
		t.Fatal(err)
	}
	if code, out := admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Ann"}); code != 400 {
		t.Errorf("a new link from it: %d %v", code, out)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/me", strings.NewReader("{}"))
	req.Header.Set("Remote-User", "bob")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	got, err := client(srv, "bob").Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	if b, _ := io.ReadAll(got.Body); got.StatusCode != 403 || !strings.Contains(string(b), "invitation-required") {
		t.Errorf("an account from it: %d %s", got.StatusCode, b)
	}
}

// An invitation's last use deletes its sign-up link at the identity
// provider: the link would still make accounts there.
func TestInviteUsedUpDropsItsLink(t *testing.T) {
	var mu sync.Mutex
	var dropped []string
	links := &fakeSignUps{
		link: func(context.Context, string, int, time.Time) (string, string, error) {
			return "https://auth.example.org/st/tok1", "t1", nil
		},
		drop: func(_ context.Context, id string) error {
			mu.Lock()
			defer mu.Unlock()
			dropped = append(dropped, id)
			return nil
		}}
	var tmpl string
	panel := http.NewServeMux()
	srv, _ := newServerWith(t, options{modules: []feature.Feature{invites.Feature{}}, template: &tmpl, admin: panel, signUps: links})
	admin := func(method, path string, body any) map[string]any {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(method, "/admin/api/modules/invites"+path, bytes.NewReader(b)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	it := admin("POST", "/templates", map[string]any{"name": "One", "accountTemplate": tmpl, "accessDays": 0, "validDays": 10, "maxUses": 1})
	full, _ := admin("POST", "/invites", map[string]any{"template": it["id"], "label": "Bob"})["link"].(string)
	res, _ := openInvitation(t, srv, strings.TrimPrefix(full, "https://media.example.org"))
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "__Host-overfin-invite" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no invitation cookie")
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/me", strings.NewReader("{}"))
	req.Header.Set("Remote-User", "bob")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	r, err := client(srv, "bob").Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 201 {
		t.Fatalf("with the invitation: %d", r.StatusCode)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		got := fmt.Sprint(dropped)
		mu.Unlock()
		if got == "[t1]" {
			return
		}
	}
	t.Errorf("the used-up invitation's link wasn't deleted: %v", dropped)
}
