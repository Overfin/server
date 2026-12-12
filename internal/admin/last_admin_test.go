package admin

import (
	"context"
	"testing"

	"github.com/overfin/server/internal/store"
)

// The only admin's account (Overfin's own sign-in) can be deleted, their
// person with it (decided 2026-12-12: the panel has its own login).
func TestLastAdminAccountDeleted(t *testing.T) {
	ctx := context.Background()
	_, b, db, _ := signedInPanel(t)
	u, err := db.CreateUser(ctx, "admin@example.org", true)
	if err != nil {
		t.Fatal(err)
	}
	acct, _, err := db.CreateAccount(ctx, u.Subject, store.NewOwner{Name: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	if rec := b.do("DELETE", "/admin/api/accounts/"+acct.ID, "", nil); rec.Code != 204 {
		t.Errorf("the last admin's account: %d %s", rec.Code, rec.Body)
	}
	if has, _ := db.HasAdmin(ctx); has {
		t.Error("an admin left")
	}
}
