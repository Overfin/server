package store

import (
	"context"
	"testing"
	"time"
)

// Disabling someone ends their sessions with their logins: kept, they
// stayed in the device list, and a login after they were enabled again
// took one up, on the profile it was on.
func TestDisabledSessionsGone(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	u, err := s.CreateUser(ctx, "bob@example.org", false)
	if err != nil {
		t.Fatal(err)
	}
	acct, _, err := s.CreateAccount(ctx, u.Subject, NewOwner{Name: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := s.CreateSession(ctx, acct.ID, "", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserDisabled(ctx, u.Subject, true); err != nil {
		t.Fatal(err)
	}
	if sess, _ := s.SessionByToken(ctx, token); sess != nil {
		t.Error("a session kept after disabling")
	}
}
