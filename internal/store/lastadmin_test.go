package store

import (
	"context"
	"errors"
	"testing"
)

// The last admin can't be unmarked nor removed: nobody could come in, and
// the server would start on its setup again. Another admin can.
func TestLastAdminKept(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a, err := s.CreateUser(ctx, "a@example.org", true)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.CreateUser(ctx, "b@example.org", true)
	if err := s.SetUserAdmin(ctx, b.Subject, false); err != nil {
		t.Fatalf("unmarking one of two admins: %v", err)
	}
	if err := s.SetUserAdmin(ctx, a.Subject, false); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("unmarking the last admin: %v", err)
	}
	if err := s.DeleteUser(ctx, a.Subject); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("removing the last admin: %v", err)
	}
	if has, _ := s.HasAdmin(ctx); !has {
		t.Fatal("no admin left")
	}
	if err := s.DeleteUser(ctx, b.Subject); err != nil {
		t.Errorf("removing someone else: %v", err)
	}
	if err := s.SetUserAdmin(ctx, "nobody", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown person: %v", err)
	}
	if err := s.SetUserAdmin(ctx, a.Subject, true); err != nil {
		t.Errorf("an admin marked again: %v", err)
	}
}
