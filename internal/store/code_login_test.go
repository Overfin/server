package store

import (
	"context"
	"testing"
	"time"
)

// A login made through a screen code is known as such; others aren't.
func TestCodeLogin(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, code, err := s.CreateCodeLogin(ctx, "subject-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, typed, err := s.CreateLogin(ctx, "subject-1", nil, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := s.LoginByToken(ctx, code); err != nil || !l.ByCode {
		t.Errorf("by code: %+v %v", l, err)
	}
	if l, err := s.LoginByToken(ctx, typed); err != nil || l.ByCode {
		t.Errorf("typed: %+v %v", l, err)
	}
	if l, _ := s.LoginByToken(ctx, code); l != nil {
		if l2, err := s.LoginByID(ctx, l.ID); err != nil || !l2.ByCode {
			t.Errorf("by ID: %+v %v", l2, err)
		}
	}
}
