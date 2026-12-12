package store

import (
	"context"
	"errors"
	"testing"
)

// The last admin can be unmarked and removed (decided 2026-12-12: the
// panel has its own login).
func TestLastAdminMayGo(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a, err := s.CreateUser(ctx, "a@example.org", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserAdmin(ctx, a.Subject, false); err != nil {
		t.Errorf("unmarking the last admin: %v", err)
	}
	if err := s.SetUserAdmin(ctx, a.Subject, true); err != nil {
		t.Errorf("an admin marked again: %v", err)
	}
	if err := s.DeleteUser(ctx, a.Subject); err != nil {
		t.Errorf("removing the last admin: %v", err)
	}
	if has, _ := s.HasAdmin(ctx); has {
		t.Error("an admin left")
	}
	if err := s.SetUserAdmin(ctx, "nobody", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown person: %v", err)
	}
}
