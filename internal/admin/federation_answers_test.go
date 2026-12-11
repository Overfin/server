package admin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/msfp-io/msfp-go"
	"github.com/msfp-io/msfp-go/wire"
)

// A pairing code withdrawn: listed no more; again, or one that isn't, not
// found. A peer's new key confirmed when none is waiting: said so; a
// server that isn't one, not found, for its refused key too. A group's
// request or join answered in a group that isn't: not found.
func TestFederationAnswersRefused(t *testing.T) {
	b, _, db := fedPanel(t, "A")
	rec := b.do("POST", "/admin/api/federation/codes", `{"note":"x"}`, nil)
	var made struct{ ID string }
	json.Unmarshal(rec.Body.Bytes(), &made)
	if rec.Code != 201 {
		t.Fatalf("code: %d", rec.Code)
	}
	if rec := b.do("DELETE", "/admin/api/federation/codes/"+made.ID, "", nil); rec.Code != 204 {
		t.Fatalf("withdraw: %d %s", rec.Code, rec.Body)
	}
	if s := readState(t, b); len(s.Codes) != 0 {
		t.Errorf("still listed: %+v", s.Codes)
	}
	for _, id := range []string{made.ID, "nope"} {
		if rec := b.do("DELETE", "/admin/api/federation/codes/"+id, "", nil); rec.Code != 404 {
			t.Errorf("withdraw %s: %d", id, rec.Code)
		}
	}

	putPeer(t, db, msfp.PeerRecord{ID: "peer-1", Name: "B", State: msfp.Paired})
	if rec := b.do("POST", "/admin/api/federation/peers/peer-1/confirm-key", `{}`, nil); rec.Code != 409 || !strings.Contains(rec.Body.String(), "no-pending-key") {
		t.Errorf("no key waiting: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/admin/api/federation/peers/nobody/confirm-key"} {
		if rec := b.do("POST", path, `{}`, nil); rec.Code != 404 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	if rec := b.do("DELETE", "/admin/api/federation/peers/nobody/refused", "", nil); rec.Code != 404 {
		t.Errorf("a refused key of nobody: %d", rec.Code)
	}
	for _, path := range []string{
		"/admin/api/federation/groups/nogroup/requests/a@b.c/accept",
		"/admin/api/federation/groups/nogroup/requests/a@b.c/refuse",
		"/admin/api/federation/groups/nogroup/joins/peer-1/refuse",
	} {
		if rec := b.do("POST", path, `{}`, nil); rec.Code != 404 {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

// A peer's new key is confirmed only as the fingerprint the operator
// compared: another key waiting in its place is said, nothing confirmed;
// the one compared is.
func TestPeerKeyConfirmedAsCompared(t *testing.T) {
	b, e, db := fedPanel(t, "A")
	old, compared, other := wire.NewKey().Public(), wire.NewKey().Public(), wire.NewKey().Public()
	putPeer(t, db, msfp.PeerRecord{ID: "peer-2", Name: "B", State: msfp.Paired, Key: old,
		Pending: &wire.Rotation{Old: old, New: other}})
	body := `{"fingerprint":"` + wire.Fingerprint(compared) + `"}`
	if rec := b.do("POST", "/admin/api/federation/peers/peer-2/confirm-key", body, nil); rec.Code != 409 || !strings.Contains(rec.Body.String(), "key-changed") {
		t.Fatalf("another key waiting: %d %s", rec.Code, rec.Body)
	}
	if rec := b.do("POST", "/admin/api/federation/peers/peer-2/confirm-key", `{}`, nil); rec.Code != 409 || !strings.Contains(rec.Body.String(), "key-changed") {
		t.Fatalf("no fingerprint: %d %s", rec.Code, rec.Body)
	}
	if p, err := e.Peer(context.Background(), "peer-2"); err != nil || p.Fingerprint != wire.Fingerprint(old) {
		t.Fatalf("confirmed anyway: %s %v", p.Fingerprint, err)
	}
	body = `{"fingerprint":"` + wire.Fingerprint(other) + `"}`
	if rec := b.do("POST", "/admin/api/federation/peers/peer-2/confirm-key", body, nil); rec.Code != 200 {
		t.Fatalf("the key compared: %d %s", rec.Code, rec.Body)
	}
}
