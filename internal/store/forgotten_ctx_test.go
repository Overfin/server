package store

import (
	"context"
	"testing"
)

type ctxForgetter struct{ profiles, account error }

func (f *ctxForgetter) ForgetProfiles(ctx context.Context, _, _ []string) []string {
	f.profiles = ctx.Err()
	return nil
}
func (f *ctxForgetter) ForgetAccount(ctx context.Context, _ string, _ []string) []string {
	f.account = ctx.Err()
	return nil
}

// The core's deletion committed, the request ending (its client gone)
// doesn't stop the modules forgetting what they hold.
func TestForgottenOutlivesTheRequest(t *testing.T) {
	s := openTest(t)
	f := &ctxForgetter{}
	s.SetForgetter(f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.forgotten(ctx, []string{"prof_x"}, "acct_x")
	if f.profiles != nil || f.account != nil {
		t.Errorf("modules told with an ended context: %v, %v", f.profiles, f.account)
	}
}
