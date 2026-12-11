package store

import (
	"context"
	"testing"
	"time"
)

// What a profile may see changing moves the number the backend sends its
// gateway (migration 107); a change that narrows nothing doesn't.
func TestAccessChanges(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	last := func() int64 {
		n, err := s.AccessChange(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	acct, prof, err := s.CreateAccount(ctx, "subject-1", owner("1"))
	if err != nil {
		t.Fatal(err)
	}
	start := last()
	if err := s.SetAudioLanguage(ctx, acct.ID, prof.ID, "original"); err != nil {
		t.Fatal(err)
	}
	if last() != start {
		t.Error("a profile's own choice counted as an access change")
	}
	steps := []struct {
		name string
		do   func() error
	}{
		{"libraries", func() error {
			return s.SetProfileLimits(ctx, acct.ID, prof.ID, ProfileLimits{SetLibraries: true, Libraries: []string{"lib1"}, SetTags: true, BlockedTags: nil})
		}},
		{"categories", func() error {
			return s.SetProfileLimits(ctx, acct.ID, prof.ID, ProfileLimits{SetCategories: true, Categories: []string{"cat_1"}})
		}},
		{"kids titles", func() error { on := true; return s.SetProfileKidsTitles(ctx, acct.ID, prof.ID, &on) }},
	}
	for _, st := range steps {
		before := last()
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if last() <= before {
			t.Errorf("%s: not counted", st.name)
		}
	}
	other, err := s.AddProfile(ctx, acct.ID, NewProfile{Name: "Kid", Kind: "standard"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	before := last()
	if err := s.DeleteProfile(ctx, acct.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if last() <= before {
		t.Error("a deleted profile: not counted")
	}
	// A login switching profiles (migration 143): the gateway keeps its
	// answers per login. The same profile again changes nothing.
	kid, err := s.AddProfile(ctx, acct.ID, NewProfile{Name: "Kid 2", Kind: "standard"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := s.CreateSession(ctx, acct.ID, prof.ID, "phone", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	before = last()
	if err := s.SetActiveProfile(ctx, sess.ID, acct.ID, kid.ID); err != nil {
		t.Fatal(err)
	}
	if last() <= before {
		t.Error("a profile switch: not counted")
	}
	before = last()
	if err := s.SetActiveProfile(ctx, sess.ID, acct.ID, kid.ID); err != nil {
		t.Fatal(err)
	}
	if last() != before {
		t.Error("the same profile again counted")
	}
	// A new ratings country moves every title's age.
	before = last()
	if err := s.SetRatingsCountry(ctx, "FR"); err != nil {
		t.Fatal(err)
	}
	if last() <= before {
		t.Error("a ratings country: not counted")
	}
	before = last()
	if err := s.SetRatingsCountry(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if last() <= before {
		t.Error("the ratings country removed: not counted")
	}
	// Only the last number is kept.
	var rows int
	s.read.QueryRowContext(ctx, `SELECT count(*) FROM access_changes`).Scan(&rows)
	if rows != 1 {
		t.Errorf("%d rows kept", rows)
	}
}
