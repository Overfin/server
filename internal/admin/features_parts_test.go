package admin

import (
	"encoding/json"
	"testing"
)

// Features & limits and Registration each send their own part: one
// saved after the other keeps what the other saved.
func TestFeaturesSavedByParts(t *testing.T) {
	p, b, _, _ := signedInPanel(t)
	feats := p.Features.(*memFeatures)
	feats.f.Modules = map[string]map[string]string{"migration": {"from": "http://old.example"}}
	if rec := b.do("PUT", "/admin/api/features", `{"modules":{"invites":{"required":"on"}}}`, nil); rec.Code != 200 {
		t.Fatalf("registration's: %d %s", rec.Code, rec.Body)
	}
	limits := feats.f.Limits
	limits.MaxTranscodesTotal = 3
	body, _ := json.Marshal(map[string]any{"limits": limits})
	if rec := b.do("PUT", "/admin/api/features", string(body), nil); rec.Code != 200 {
		t.Fatalf("features': %d %s", rec.Code, rec.Body)
	}
	if feats.f.Limits.MaxTranscodesTotal != 3 || feats.f.Modules["invites"]["required"] != "on" || feats.f.Modules["migration"]["from"] != "http://old.example" {
		t.Errorf("after both: %+v", feats.f)
	}
}
