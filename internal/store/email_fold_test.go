package store

import (
	"context"
	"errors"
	"testing"
)

// Addresses compare with every letter's case folded: "Élise@" and
// "élise@" are one person, found by either.
func TestEmailFolded(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	elise, err := s.CreateUser(ctx, "Élise@example.org", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "élise@example.org", false); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("the other case: %v", err)
	}
	if u, err := s.UserByEmail(ctx, "ÉLISE@EXAMPLE.ORG"); err != nil || u.Subject != elise.Subject {
		t.Errorf("found by another case: %+v %v", u, err)
	}
}

// Two people made before (migration 176) are both kept, each found by
// their address as typed, and counted for the log.
func TestEmailTwinsKept(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, 175)
	// As CreateUser wrote them then, a second apart.
	for i, email := range []string{"Élise@example.org", "élise@example.org"} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO users (subject, email, admin, created_at) VALUES (?, ?, 0, ?)`,
			"usr_"+string(rune('a'+i)), email, 1000+i); err != nil {
			t.Fatal(err)
		}
	}
	first, second := &User{Subject: "usr_a"}, &User{Subject: "usr_b"}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := s.EmailTwins(ctx); err != nil || n != 1 {
		t.Errorf("twins: %d %v", n, err)
	}
	for _, c := range []struct{ email, subject string }{{"Élise@example.org", first.Subject}, {"élise@example.org", second.Subject}} {
		if u, err := s.UserByEmail(ctx, c.email); err != nil || u.Subject != c.subject {
			t.Errorf("%s: %+v %v", c.email, u, err)
		}
	}
}
