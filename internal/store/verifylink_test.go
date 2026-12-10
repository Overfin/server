package store

import (
	"context"
	"testing"
	"time"
)

// A link confirming the address signs in: ending someone's logins (sign
// out everywhere, a disabled account) or the others' ends it too.
func TestEndingLoginsEndsVerifyLinks(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	for _, end := range []string{"all", "others"} {
		u, err := s.CreateUser(ctx, end+"@example.org", false)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AddEmailLink(ctx, EmailLink{Subject: u.Subject, LinkHash: []byte(end), Purpose: "verify", Expires: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if end == "all" {
			err = s.DeleteLogins(ctx, u.Subject)
		} else {
			err = s.DeleteOtherLogins(ctx, u.Subject, "login_kept")
		}
		if err != nil {
			t.Fatal(err)
		}
		if who, err := s.PeekEmailLink(ctx, "verify", []byte(end)); err == nil {
			t.Errorf("%s: the verify link still works, for %s", end, who)
		}
	}
}
