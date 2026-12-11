package store

import (
	"context"
	"testing"
	"time"
)

// Migration 173 puts in kids mode the logins with a session on a kids
// profile when Overfin is upgraded, on that profile; the others stay out.
func TestLoginKidsFromSessions(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, 172)
	acct, owner, err := s.CreateAccount(ctx, "ann", NewOwner{Name: "Ann"})
	if err != nil {
		t.Fatal(err)
	}
	age := 8
	kid, err := s.AddProfile(ctx, acct.ID, NewProfile{Name: "Kid", Kind: "kids", MaxAge: &age}, 10)
	if err != nil {
		t.Fatal(err)
	}
	login := func(profile string) string {
		t.Helper()
		l, _, err := s.CreateLogin(ctx, "ann", nil, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := s.CreateSession(ctx, acct.ID, profile, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetSessionLogin(ctx, sess.ID, l.ID); err != nil {
			t.Fatal(err)
		}
		return l.ID
	}
	child, parent := login(kid.ID), login(owner.ID)
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if l, err := s.LoginByID(ctx, child); err != nil || !l.Kids || l.KidsProfileID != kid.ID {
		t.Errorf("the child's login: %+v %v", l, err)
	}
	if l, err := s.LoginByID(ctx, parent); err != nil || l.Kids || l.KidsProfileID != "" {
		t.Errorf("the parent's login: %+v %v", l, err)
	}
	// Its kids profile deleted, the login stays in kids mode, on none.
	if err := s.DeleteProfile(ctx, acct.ID, kid.ID); err != nil {
		t.Fatal(err)
	}
	if l, err := s.LoginByID(ctx, child); err != nil || !l.Kids || l.KidsProfileID != "" {
		t.Errorf("the child's login, its profile deleted: %+v %v", l, err)
	}
}
