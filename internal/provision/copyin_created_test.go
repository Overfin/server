package provision

import (
	"context"
	"testing"

	"github.com/overfin/server/internal/identity"
	"github.com/overfin/server/internal/store"
)

// Created is "told of each account made (notices)": an account made by
// copying a history is one too.
func TestCopyInTellsCreated(t *testing.T) {
	p, _, from := copySetup(t, "")
	var told []string
	p.Created = func(a *store.Account) { told = append(told, a.ID) }
	acct, _, err := p.CopyIn(context.Background(), identity.Identity{Subject: "alice-subject"}, from, "alice", alicePass, history, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0] != acct.ID {
		t.Errorf("Created told of %v, want [%s]: no joined notice for an account made by a history copy", told, acct.ID)
	}
	if _, _, err := p.Create(context.Background(), identity.Identity{Subject: "bob"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(told) != 2 {
		t.Errorf("Create: told %v", told)
	}
}
