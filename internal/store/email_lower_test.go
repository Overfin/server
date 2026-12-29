package store

import (
	"context"
	"errors"
	"testing"
)

// Emails are kept in lower case, every letter's, whichever way someone is
// added, and found by any case.
func TestEmailsLowerCase(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.CreateUser(ctx, "Élise@Example.org", false); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportUser(ctx, "usr_imported", "Zoé@Example.org", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterUser(ctx, "René@Example.org", "", "code"); err != nil {
		t.Fatal(err)
	}
	for typed, kept := range map[string]string{
		"ÉLISE@EXAMPLE.ORG": "élise@example.org",
		"ZOÉ@example.org":   "zoé@example.org",
		"RENÉ@example.org":  "rené@example.org",
	} {
		if u, err := s.UserByEmail(ctx, typed); err != nil || u.Email != kept {
			t.Errorf("%s: %+v %v", typed, u, err)
		}
		if _, err := s.CreateUser(ctx, typed, false); !errors.Is(err, ErrEmailTaken) {
			t.Errorf("%s created again: %v", typed, err)
		}
		if err := s.ImportUser(ctx, "usr_again", typed, false); !errors.Is(err, ErrEmailTaken) {
			t.Errorf("%s imported again: %v", typed, err)
		}
		if _, err := s.RegisterUser(ctx, typed, "", "code"); !errors.Is(err, ErrEmailTaken) {
			t.Errorf("%s registered again: %v", typed, err)
		}
	}
}

// Emails kept as typed before are lowered (migration 189). Of two that
// differ only by an accented letter's case, the one whose accented letters
// are in lower case already keeps it, else the older; the other stays as
// typed.
func TestEmailsLowered(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, 188)
	for i, p := range []struct{ subject, email string }{
		{"usr_ann", "Ann@Example.org"},
		{"usr_elise1", "Élise@example.org"},
		{"usr_elise2", "élise@example.org"},
		{"usr_zoe1", "ZOÉ@example.org"},
		{"usr_zoe2", "Zoé@example.org"},
		{"usr_aeo1", "ÀéÔ@example.org"},
		{"usr_aeo2", "àÉÔ@example.org"},
	} {
		// As RegisterUser wrote them, without email_key.
		if _, err := s.db.ExecContext(ctx, `INSERT INTO users (subject, email, admin, created_at) VALUES (?, ?, 0, ?)`,
			p.subject, p.email, 1000+i); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for subject, want := range map[string]string{
		"usr_ann":    "ann@example.org",
		"usr_elise1": "Élise@example.org",
		"usr_elise2": "élise@example.org",
		"usr_zoe1":   "ZOÉ@example.org",
		"usr_zoe2":   "zoé@example.org",
		"usr_aeo1":   "àéô@example.org",
		"usr_aeo2":   "àÉÔ@example.org",
	} {
		if u, err := s.UserBySubject(ctx, subject); err != nil || u.Email != want {
			t.Errorf("%s: %+v %v, want %s", subject, u, err, want)
		}
	}
	for email, subject := range map[string]string{"ANN@example.org": "usr_ann", "Élise@example.org": "usr_elise2", "ZOÉ@example.org": "usr_zoe2", "ÀÉÔ@example.org": "usr_aeo1"} {
		if u, err := s.UserByEmail(ctx, email); err != nil || u.Subject != subject {
			t.Errorf("%s: %+v %v", email, u, err)
		}
	}
}
