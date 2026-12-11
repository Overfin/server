package store

import (
	"context"
	"slices"
	"testing"
)

// flaky fails for module "b" until fixed, and records what it was told.
type flaky struct {
	fixed    bool
	profiles map[string][]string // by module
	accounts map[string][]string
}

func (f *flaky) told(only []string) (ok, failed []string) {
	for _, m := range []string{"a", "b"} {
		if only != nil && !slices.Contains(only, m) {
			continue
		}
		if m == "b" && !f.fixed {
			failed = append(failed, m)
		} else {
			ok = append(ok, m)
		}
	}
	return ok, failed
}

func (f *flaky) ForgetProfiles(_ context.Context, ids, only []string) []string {
	ok, failed := f.told(only)
	for _, m := range ok {
		f.profiles[m] = append(f.profiles[m], ids...)
	}
	return failed
}

func (f *flaky) ForgetAccount(_ context.Context, id string, only []string) []string {
	ok, failed := f.told(only)
	for _, m := range ok {
		f.accounts[m] = append(f.accounts[m], id)
	}
	return failed
}

// A module that failed to forget a deleted account (its database busy)
// is told again, it alone, until it does: before, it was only logged, and
// what it held about the account stayed.
func TestFailedForgetsRetried(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	f := &flaky{profiles: map[string][]string{}, accounts: map[string][]string{}}
	s.SetForgetter(f)
	a, own, _ := s.CreateAccount(ctx, "subject", owner("1"))
	if err := s.DeleteAccount(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.accounts["b"]) != 0 || len(f.accounts["a"]) != 1 {
		t.Fatalf("told: %v", f.accounts)
	}
	if left, err := s.RetryForgets(ctx); err != nil || left != 2 { // its profiles, its account
		t.Errorf("still failing: %d left, %v", left, err)
	}
	f.fixed = true
	if left, err := s.RetryForgets(ctx); err != nil || left != 0 {
		t.Errorf("fixed: %d left, %v", left, err)
	}
	if !slices.Equal(f.accounts["b"], []string{a.ID}) || !slices.Equal(f.profiles["b"], []string{own.ID}) {
		t.Errorf("b told again: %v %v", f.accounts, f.profiles)
	}
	if len(f.accounts["a"]) != 1 || len(f.profiles["a"]) != 1 {
		t.Errorf("a told twice: %v %v", f.accounts, f.profiles)
	}
	if left, err := s.RetryForgets(ctx); err != nil || left != 0 || len(f.accounts["b"]) != 1 {
		t.Errorf("after: %d left, %v, %v", left, err, f.accounts)
	}
}
