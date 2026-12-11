package admin

import (
	"encoding/json"
	"testing"
)

// Limits a group can't be lent, sent with its code: refused before the
// code is spent, which stays usable with right ones.
func TestGroupJoinRefusesBadLimitsFirst(t *testing.T) {
	a, _, _ := fedPanel(t, "A")
	b, _, _ := fedPanel(t, "B")
	rec := a.do("POST", "/admin/api/federation/groups", `{"name":"Family","waitDays":0,"capPerDay":5}`, nil)
	var g struct{ ID string }
	json.Unmarshal(rec.Body.Bytes(), &g)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	rec = a.do("POST", "/admin/api/federation/codes", `{"note":"for B","group":"`+g.ID+`","uses":1}`, nil)
	var made struct{ Code string }
	json.Unmarshal(rec.Body.Bytes(), &made)
	if rec.Code != 201 {
		t.Fatalf("code: %d %s", rec.Code, rec.Body)
	}
	bad, _ := json.Marshal(map[string]any{"code": made.Code, "limits": map[string]int{"streams": 1, "transcodes": 2}})
	if rec := b.do("POST", "/admin/api/federation/peers", string(bad), nil); rec.Code != 400 {
		t.Fatalf("more transcodes than streams: %d %s", rec.Code, rec.Body)
	}
	if s := readState(t, b); len(s.Peers) != 0 {
		t.Fatalf("joined anyway: %+v", s.Peers)
	}
	good, _ := json.Marshal(map[string]any{"code": made.Code, "limits": map[string]int{"streams": 2, "transcodes": 1}})
	if rec := b.do("POST", "/admin/api/federation/peers", string(good), nil); rec.Code != 201 {
		t.Fatalf("right limits: %d %s", rec.Code, rec.Body)
	}
}
