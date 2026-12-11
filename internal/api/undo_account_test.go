package api_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/overfin/server/internal/feature"
	"github.com/overfin/server/internal/password"
	"github.com/overfin/server/internal/store"
)

// failingCreation refuses once an account is made, as any module's
// AccountCreated failing would.
type failingCreation struct{}

func (failingCreation) Info() feature.Info                                      { return feature.Info{Name: "failing", Description: "x"} }
func (failingCreation) Setup(feature.Host) error                                { return nil }
func (failingCreation) ForgetProfiles(context.Context, *sql.DB, []string) error { return nil }
func (failingCreation) ForgetAccount(context.Context, *sql.DB, string) error    { return nil }
func (failingCreation) NewAccount(context.Context, feature.Host, *http.Request) (*feature.AccountPlan, error) {
	return nil, nil
}
func (failingCreation) AccountCreated(context.Context, feature.Host, *http.Request, string, *feature.AccountPlan) error {
	return errors.New("refused")
}

// An account whose making failed leaves none, the person behind it kept:
// their email, password and login stay, to try again.
func TestUndoneAccountKeepsPerson(t *testing.T) {
	var st *store.Store
	srv, _ := newServerWith(t, options{managed: true, mailbox: &mailbox{}, store: &st, modules: []feature.Feature{failingCreation{}}})
	ctx := context.Background()
	ann, _ := st.CreateUser(ctx, "ann@example.org", false)
	hash, _ := password.Hash("a long password 1")
	st.SetPassword(ctx, ann.Subject, hash)
	b := newBrowser(srv)
	if c, out := signinPost(t, b, srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"})); c != 200 {
		t.Fatalf("signin: %d %v", c, out)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/me", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	res, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode < 400 {
		t.Fatalf("POST /me: %d", res.StatusCode)
	}
	if _, err := st.AccountBySubject(ctx, ann.Subject); err == nil {
		t.Error("the account wasn't undone")
	}
	if _, err := st.UserBySubject(ctx, ann.Subject); err != nil {
		t.Errorf("the person: %v", err)
	}
	if c, out := signinPost(t, newBrowser(srv), srv, "/api/v1/signin", checked(t, srv, map[string]any{"email": "ann@example.org", "password": "a long password 1"})); c != 200 {
		t.Errorf("signing in again: %d %v", c, out)
	}
}
