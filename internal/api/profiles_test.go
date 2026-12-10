package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/store"
)

func TestSessionCookie(t *testing.T) {
	srv, _ := newServer(t)
	req, _ := http.NewRequest("GET", srv.URL+"/api/v1/me", nil)
	req.Header.Set("Remote-User", subject)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	c := res.Header.Get("Set-Cookie")
	for _, want := range []string{"__Host-overfin=", "Path=/", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !strings.Contains(c, want) {
			t.Errorf("cookie lacks %q: %s", want, c)
		}
	}
	if strings.Contains(c, "Domain=") {
		t.Errorf("cookie has a Domain: %s", c)
	}
}

// A cookie only counts for the account it was made for.
func TestStolenCookieIsIgnored(t *testing.T) {
	srv, _ := newServer(t)
	getAs(t, srv, subject, "/api/v1/me") // gives the test subject a session
	stolen := client(srv, subject).Jar.Cookies(mustURL(srv.URL))

	thief := &http.Client{Transport: srv.Client().Transport}
	thief.Jar, _ = cookiejar.New(nil)
	thief.Jar.SetCookies(mustURL(srv.URL), stolen)
	req, _ := http.NewRequest("GET", srv.URL+"/api/v1/sessions", nil)
	req.Header.Set("Remote-User", "other-subject")
	res, err := thief.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Items []struct{ ID string } }
	json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if len(out.Items) != 1 {
		t.Fatalf("other account's sessions: %+v", out)
	}
	_, mine := getAs(t, srv, subject, "/api/v1/sessions")
	if strings.Contains(mine, out.Items[0].ID) {
		t.Error("the stolen cookie gave access to the victim's session")
	}
}

func TestProfilesAndSwitching(t *testing.T) {
	srv, _ := newServer(t)

	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	var partner struct{ ID, Name string }
	json.Unmarshal([]byte(body), &partner)
	if code, _ := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`); code != http.StatusConflict {
		t.Errorf("same name twice: %d", code)
	}
	for _, bad := range []string{`{"name":""}`, `{"name":"<b>x</b>"}`, `{"name":"x","kind":"kids"}`, `{"name":"x","pin":"1234"}`, `{"name":"` + strings.Repeat("a", 40) + `"}`, `{"name":"x","theme":"blue"}`} {
		if code, _ := post(t, srv, "/api/v1/profiles", bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}

	// Switch to the partner, which then lists the libraries.
	if code, body := post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}
	_, me := getAs(t, srv, subject, "/api/v1/me")
	if !strings.Contains(me, partner.ID) {
		t.Errorf("active profile after switching: %s", me)
	}
	if code, _ := getAs(t, srv, subject, "/api/v1/libraries"); code != 200 {
		t.Errorf("libraries: %d", code)
	}

	// The partner profile isn't the owner: no managing profiles or sessions.
	if code, _ := post(t, srv, "/api/v1/profiles", `{"name":"Third"}`); code != http.StatusForbidden {
		t.Errorf("non-owner created a profile: %d", code)
	}
	req, _ := http.NewRequest("DELETE", srv.URL+"/api/v1/sessions", nil)
	req.Header.Set("Remote-User", subject)
	res, _ := client(srv, subject).Do(req)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("non-owner ended other sessions: %d", res.StatusCode)
	}
	if code, list := getAs(t, srv, subject, "/api/v1/profiles"); code != 200 || !strings.Contains(list, `"Partner"`) || !strings.Contains(list, `"Main"`) {
		t.Errorf("profile list: %d %s", code, list)
	}
}

func put(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Header.Set("Remote-User", subject)
	req.Header.Set("Content-Type", "application/json")
	res, err := client(srv, subject).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestKidsProfiles(t *testing.T) {
	srv, _ := newServer(t)

	for _, bad := range []string{`{"name":"Kid","kind":"kids"}`, `{"name":"Kid","kind":"kids","maxAge":-1}`,
		`{"name":"Kid","kind":"kids","maxAge":22}`, `{"name":"Kid","kind":"kids","maxAge":"8"}`,
		`{"name":"Kid","maxAge":8}`, `{"name":"Kid","kind":"teen","maxAge":8}`} {
		if code, _ := post(t, srv, "/api/v1/profiles", bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	// The owner profile is never a kids profile.
	if code, _ := put(t, srv, "PATCH", "/api/v1/profiles/"+ownerID(t, srv), `{"kind":"kids","maxAge":8}`); code != http.StatusBadRequest {
		t.Errorf("owner as kids: %d", code)
	}
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":8}`)
	if code != http.StatusCreated || !strings.Contains(body, `"maxAge":8`) || strings.Contains(body, "ageNeeded") {
		t.Fatalf("create: %d %s", code, body)
	}
	var kid struct{ ID string }
	json.Unmarshal([]byte(body), &kid)
	// Overfin holds it to its age (Library.access).

	// The owner's PIN guards limits once the owner has one.
	if code, body := put(t, srv, "PUT", "/api/v1/profiles/"+ownerID(t, srv)+"/pin", `{"pin":"1234"}`); code != 204 {
		t.Fatalf("set owner PIN: %d %s", code, body)
	}
	if code, body := put(t, srv, "PUT", "/api/v1/profiles/"+ownerID(t, srv)+"/pin", `{"pin":"9999"}`); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Errorf("changing a PIN: %d %s", code, body)
	}
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+kid.ID, `{"maxAge":12}`); code != 403 || !strings.Contains(body, "pin-required") {
		t.Errorf("raise without PIN: %d %s", code, body)
	}
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+kid.ID, `{"maxAge":12,"pin":"0000"}`); code != 403 || !strings.Contains(body, "pin-incorrect") {
		t.Errorf("raise with a wrong PIN: %d %s", code, body)
	}
	// Right PIN, but too soon after a wrong one.
	code, body = put(t, srv, "PATCH", "/api/v1/profiles/"+kid.ID, `{"maxAge":12,"pin":"1234"}`)
	var wait struct{ RetryAfter int }
	json.Unmarshal([]byte(body), &wait)
	if code != 429 || wait.RetryAfter < 1 || wait.RetryAfter > 2 {
		t.Errorf("right PIN too soon: %d %s", code, body)
	}
	time.Sleep(time.Duration(wait.RetryAfter) * time.Second)
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+kid.ID, `{"maxAge":12,"pin":"1234"}`); code != 200 ||
		!strings.Contains(body, `"maxAge":12`) {
		t.Errorf("raise: %d %s", code, body)
	}
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+kid.ID, `{"kind":"standard","pin":"1234"}`); code != 200 || strings.Contains(body, "maxAge") {
		t.Errorf("graduate: %d %s", code, body)
	}
	if code, _ := getAs(t, srv, subject, "/api/v1/ratings"); code != 404 && code != 405 {
		t.Errorf("ratings, gone: %d", code)
	}
}

// Switching takes the profile's PIN; from a kids profile to a standard
// one, a fresh login to the account first (decided 2026-12-04); between
// kids profiles, nothing.
func TestSwitchingNeedsThePIN(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{store: &st})
	owner := ownerID(t, srv)
	var kid, kid2 struct{ ID string }
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":0}`)
	json.Unmarshal([]byte(body), &kid)
	_, body = post(t, srv, "/api/v1/profiles", `{"name":"Kid two","kind":"kids","maxAge":8}`)
	json.Unmarshal([]byte(body), &kid2)

	// Into an unprotected profile: no PIN.
	if code, body := post(t, srv, "/api/v1/profiles/"+kid.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate kid: %d %s", code, body)
	}
	// Kids to kids: free.
	if code, body := post(t, srv, "/api/v1/profiles/"+kid2.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("kid to kid: %d %s", code, body)
	}
	// A kids profile can't lock itself, nor manage another's PIN.
	if code, _ := put(t, srv, "PUT", "/api/v1/profiles/"+kid2.ID+"/pin", `{"pin":"5555"}`); code != 403 {
		t.Errorf("kid set its own PIN: %d", code)
	}
	// To a standard profile, even one without a PIN: a fresh login first.
	if code, body := post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{}`); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Errorf("kid to the owner without a fresh login: %d %s", code, body)
	}
	// One confirmed an hour ago is no longer fresh.
	loggedInAgain(t, st, subject, time.Now().Add(-time.Hour))
	if code, body := post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{}`); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Errorf("kid to the owner, an old login: %d %s", code, body)
	}
	// Just logged in again: an unprotected standard profile at once.
	loggedInAgain(t, st, subject, time.Now())
	if code, body := post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{}`); code != 200 {
		t.Fatalf("kid to the owner after a fresh login: %d %s", code, body)
	}

	// With a PIN on the owner: the fresh login, then the PIN too.
	if code, body := put(t, srv, "PUT", "/api/v1/profiles/"+owner+"/pin", `{"pin":"1234"}`); code != 204 {
		t.Fatalf("owner's PIN: %d %s", code, body)
	}
	post(t, srv, "/api/v1/profiles/"+kid.ID+"/activate", `{}`)
	loggedInAgain(t, st, subject, time.Now().Add(-time.Hour))
	if code, body := post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{"pin":"1234"}`); code != 403 || !strings.Contains(body, "step-up-required") {
		t.Errorf("kid to the owner, the right PIN but no fresh login: %d %s", code, body)
	}
	loggedInAgain(t, st, subject, time.Now())
	if code, body := post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{}`); code != 403 || !strings.Contains(body, "pin-required") {
		t.Errorf("back to the owner without PIN: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/profiles/"+owner+"/activate", `{"pin":"1234"}`); code != 200 {
		t.Errorf("back to the owner with PIN: %d %s", code, body)
	}
}

func ownerID(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	_, body := getAs(t, srv, subject, "/api/v1/profiles")
	var out struct {
		Items []struct {
			ID    string
			Owner bool
		}
	}
	json.Unmarshal([]byte(body), &out)
	for _, p := range out.Items {
		if p.Owner {
			return p.ID
		}
	}
	t.Fatal("no owner profile")
	return ""
}

// A stream URL only works in the session that started the playback.
func TestTicketBoundToSession(t *testing.T) {
	srv := playedServer(t, options{}).srv
	_, a, _ := play(t, srv, `{"titleId":"title_movie_tmdb_949","versionId":"`+heatCopy+`","delivery":"file"}`)
	url := "/api/v1/stream/" + a.Ticket + "/file"
	if code, _ := getAs(t, srv, subject, url); code != 200 {
		t.Fatalf("own session: %d", code)
	}
	// Same person, another browser (a fresh cookie jar): no access.
	other := &http.Client{Transport: srv.Client().Transport}
	other.Jar, _ = cookiejar.New(nil)
	req, _ := http.NewRequest("GET", srv.URL+url, nil)
	req.Header.Set("Remote-User", subject)
	res, err := other.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("another session used the stream URL: %d", res.StatusCode)
	}
}

func TestLogout(t *testing.T) {
	srv, _ := newServer(t)
	getAs(t, srv, subject, "/api/v1/me")
	code, body := post(t, srv, "/api/v1/logout", `{}`)
	if code != 200 || !strings.Contains(body, `"logoutUrl":"/sign-out"`) {
		t.Errorf("logout: %d %s", code, body)
	}
	if n := len(client(srv, subject).Jar.Cookies(mustURL(srv.URL))); n != 0 {
		t.Errorf("%d cookies left after logout", n)
	}
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// With a PIN on the owner profile, no session ever lands on it without the
// PIN: not a new browser, not one whose profile was deleted.
func TestNoFallbackToAProtectedOwner(t *testing.T) {
	idp := newFakeIdP(t)
	srv, _ := newServerWith(t, options{provider: idp.provider()})
	owner := ownerID(t, srv)
	put(t, srv, "PUT", "/api/v1/profiles/"+owner+"/pin", `{"pin":"1234"}`)

	// A new browser on the same account: no profile until one is chosen.
	b := &http.Client{Transport: srv.Client().Transport}
	b.Jar, _ = cookiejar.New(nil)
	ask := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Remote-User", subject)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := b.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
	if code, body := ask("GET", "/api/v1/me", ""); code != 200 || strings.Contains(body, "activeProfile") {
		t.Errorf("me on a new browser: %d %s", code, body)
	}
	if code, body := ask("GET", "/api/v1/libraries", ""); code != 403 || !strings.Contains(body, "profile-required") {
		t.Errorf("library on a new browser: %d %s", code, body)
	}
	if code, _ := ask("GET", "/api/v1/profiles", ""); code != 200 {
		t.Errorf("the profile list must work without a profile: %d", code)
	}
	if code, body := ask("POST", "/api/v1/profiles/"+owner+"/activate", `{}`); code != 403 || !strings.Contains(body, "pin-required") {
		t.Errorf("owner without PIN: %d %s", code, body)
	}

	// A child's kids profile is deleted: their session doesn't become the
	// owner's.
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":0}`)
	kid := between(body, `"id":"`, `"`)
	if code, body := ask("POST", "/api/v1/profiles/"+kid+"/activate", `{}`); code != 200 {
		t.Fatalf("kid: %d %s", code, body)
	}
	stepUp(t, srv, idp, subject, time.Now())
	if code, body := put(t, srv, "DELETE", "/api/v1/profiles/"+kid, ""); code != 204 {
		t.Fatalf("delete kid: %d %s", code, body)
	}
	if code, body := ask("GET", "/api/v1/libraries", ""); code != 403 || !strings.Contains(body, "profile-required") {
		t.Errorf("after the kids profile was deleted: %d %s", code, body)
	}
}

// After switching profile on the same device, "what was playing?" doesn't
// tell the new profile what the previous one watched.
func TestCurrentPlaybackIsPerProfile(t *testing.T) {
	srv := playedServer(t, options{}).srv
	startDelivery(t, srv, "Laptop", `"delivery":"file"`)
	if code, _ := getAs(t, srv, subject, "/api/v1/playback/current"); code != 200 {
		t.Fatalf("own current playback: %d", code)
	}
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	post(t, srv, "/api/v1/profiles/"+between(body, `"id":"`, `"`)+"/activate", `{}`)
	if code, body := getAs(t, srv, subject, "/api/v1/playback/current"); code != 404 {
		t.Errorf("another profile's playback: %d %s", code, body)
	}
}

// Each profile picks its own look; only the owner changes another's.
func TestProfileTheme(t *testing.T) {
	srv, _ := newServer(t)
	_, me := getAs(t, srv, subject, "/api/v1/me")
	var m struct{ ActiveProfile struct{ ID string } }
	json.Unmarshal([]byte(me), &m)
	main := m.ActiveProfile.ID
	_, body := post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)

	if code, _ := put(t, srv, "PATCH", "/api/v1/profiles/"+main, `{"theme":"blue"}`); code != http.StatusBadRequest {
		t.Errorf("unknown theme: %d", code)
	}
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+main, `{"theme":"light"}`); code != 200 || !strings.Contains(body, `"theme":"light"`) {
		t.Errorf("owner's own: %d %s", code, body)
	}
	post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`)
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"theme":"dark"}`); code != 200 || !strings.Contains(body, `"theme":"dark"`) {
		t.Errorf("partner's own: %d %s", code, body)
	}
	if code, _ := put(t, srv, "PATCH", "/api/v1/profiles/"+main, `{"theme":""}`); code != http.StatusForbidden {
		t.Errorf("partner changed the owner's: %d", code)
	}
	if code, _ := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"theme":"","name":"P2"}`); code != http.StatusForbidden {
		t.Errorf("partner renamed itself with its theme: %d", code)
	}
	if _, me := getAs(t, srv, subject, "/api/v1/me"); !strings.Contains(me, `"theme":"dark"`) {
		t.Errorf("me: %s", me)
	}
	// Back to the device's.
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+partner.ID, `{"theme":""}`); code != 200 || strings.Contains(body, `"theme"`) {
		t.Errorf("device: %d %s", code, body)
	}
}

// A profile made with a look keeps it.
func TestNewProfileKeepsItsTheme(t *testing.T) {
	srv, _ := newServer(t)
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Night","theme":"dark"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	var made struct{ ID string }
	json.Unmarshal([]byte(body), &made)
	if code, body := post(t, srv, "/api/v1/profiles/"+made.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}
	if _, body := getAs(t, srv, subject, "/api/v1/me"); !strings.Contains(body, `"theme":"dark"`) {
		t.Errorf("its look: %s", body)
	}
}

// A profile's name is counted in characters, not bytes, and its spaces
// are tidied: 30 accented letters fit; 33 don't.
func TestProfileNameInCharacters(t *testing.T) {
	srv, _ := newServer(t)
	long := strings.Repeat("é", 30)
	if code, body := post(t, srv, "/api/v1/profiles", `{"name":"`+long+`"}`); code != http.StatusCreated || !strings.Contains(body, `"name":"`+long+`"`) {
		t.Errorf("30 accented letters: %d %s", code, body)
	}
	if code, body := post(t, srv, "/api/v1/profiles", `{"name":"  Bob   Smith "}`); code != http.StatusCreated || !strings.Contains(body, `"name":"Bob Smith"`) {
		t.Errorf("spaces: %d %s", code, body)
	}
	if code, _ := post(t, srv, "/api/v1/profiles", `{"name":"`+strings.Repeat("é", 33)+`"}`); code != http.StatusBadRequest {
		t.Errorf("33 characters: %d", code)
	}
	if code, _ := post(t, srv, "/api/v1/profiles", `{"name":"   "}`); code != http.StatusBadRequest {
		t.Errorf("only spaces: %d", code)
	}
}

// Another profile's limits and preferences are the owner's to see; choosing
// who's watching takes its name, kind and PIN's presence (rule 73).
func TestSiblingProfilesPrivate(t *testing.T) {
	srv, _ := newServer(t)
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Kid","kind":"kids","maxAge":12,"theme":"dark"}`)
	if code != http.StatusCreated {
		t.Fatalf("kid: %d %s", code, body)
	}
	var kid struct{ ID string }
	json.Unmarshal([]byte(body), &kid)
	code, body = post(t, srv, "/api/v1/profiles", `{"name":"Partner"}`)
	if code != http.StatusCreated {
		t.Fatalf("partner: %d %s", code, body)
	}
	var partner struct{ ID string }
	json.Unmarshal([]byte(body), &partner)

	if _, list := getAs(t, srv, subject, "/api/v1/profiles"); !strings.Contains(list, `"maxAge":12`) {
		t.Errorf("the owner doesn't see it: %s", list)
	}
	if code, body := post(t, srv, "/api/v1/profiles/"+partner.ID+"/activate", `{}`); code != 200 {
		t.Fatalf("activate: %d %s", code, body)
	}
	for _, path := range []string{"/api/v1/profiles", "/api/v1/profiles/" + kid.ID} {
		code, seen := getAs(t, srv, subject, path)
		if code != 200 || !strings.Contains(seen, `"name":"Kid"`) || !strings.Contains(seen, `"kind":"kids"`) {
			t.Errorf("%s: %d %s", path, code, seen)
		}
		if strings.Contains(seen, "maxAge") || strings.Contains(seen, `"theme":"dark"`) {
			t.Errorf("%s shows a sibling's limits: %s", path, seen)
		}
	}
}

// A name another profile has refuses the whole change: its limits stay as
// they were.
func TestProfileRenameTakenChangesNothing(t *testing.T) {
	srv, _ := newServer(t)
	if code, body := post(t, srv, "/api/v1/profiles", `{"name":"Sam"}`); code != http.StatusCreated {
		t.Fatalf("create Sam: %d %s", code, body)
	}
	code, body := post(t, srv, "/api/v1/profiles", `{"name":"Alex"}`)
	if code != http.StatusCreated {
		t.Fatalf("create Alex: %d %s", code, body)
	}
	var alex struct{ ID string }
	json.Unmarshal([]byte(body), &alex)
	if code, body := put(t, srv, "PATCH", "/api/v1/profiles/"+alex.ID, `{"name":"Sam","kind":"kids","maxAge":7}`); code != http.StatusConflict ||
		!strings.Contains(body, "name-taken") {
		t.Fatalf("taken name: %d %s", code, body)
	}
	if _, body := getAs(t, srv, subject, "/api/v1/profiles/"+alex.ID); strings.Contains(body, `"kids"`) || strings.Contains(body, `"maxAge"`) {
		t.Errorf("limits changed all the same: %s", body)
	}
}
