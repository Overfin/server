package admin

import (
	"context"
	"testing"

	"github.com/overfin/server/internal/store"
)

// Deleting the account of the only admin (Overfin's own sign-in) took
// their person with it, without the last-admin check DeleteUser and
// SetUserAdmin make: the server had no admin, and its next start served the
// setup wizard again. Refused now; with another admin, it goes.
func TestLastAdminKeptWithTheirAccount(t *testing.T) {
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
	if rec := b.do("DELETE", "/admin/api/accounts/"+acct.ID, "", nil); rec.Code != 400 {
		t.Errorf("the last admin's account deleted: %d %s", rec.Code, rec.Body)
	}
	if has, _ := db.HasAdmin(ctx); !has {
		t.Fatal("no admin left")
	}
	if _, err := db.CreateUser(ctx, "other@example.org", true); err != nil {
		t.Fatal(err)
	}
	if rec := b.do("DELETE", "/admin/api/accounts/"+acct.ID, "", nil); rec.Code != 204 {
		t.Errorf("an admin's account, another admin left: %d %s", rec.Code, rec.Body)
	}
}
