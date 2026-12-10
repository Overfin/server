package store

import (
	"context"
	"testing"
	"time"
)

// A login ended (logged out, or revoked at a re-check) takes its sessions
// with it: kept, the next login in that browser took one up again, on its
// profile (past its PIN) and as fresh as it was. Another login's stay.
func TestDeleteLoginEndsItsSessions(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	acc, prof, err := st.CreateAccount(ctx, "s1", owner("s1"))
	if err != nil {
		t.Fatal(err)
	}
	ended, _, err := st.CreateLogin(ctx, "s1", nil, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := st.CreateLogin(ctx, "s1", nil, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sess, tok, _ := st.CreateSession(ctx, acc.ID, prof.ID, "tv", time.Hour)
	keep, keptTok, _ := st.CreateSession(ctx, acc.ID, prof.ID, "phone", time.Hour)
	if err := st.SetSessionLogin(ctx, sess.ID, ended.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionLogin(ctx, keep.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteLogin(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByToken(ctx, tok); err == nil {
		t.Error("the ended login's session is still there")
	}
	if _, err := st.SessionByToken(ctx, keptTok); err != nil {
		t.Errorf("another login's session went too: %v", err)
	}
}
