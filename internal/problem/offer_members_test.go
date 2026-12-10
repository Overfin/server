package problem

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// An offer named as a problem's own member is dropped, even when that
// member is left out for being empty.
func TestOfferNamedAsMemberDropped(t *testing.T) {
	rec := httptest.NewRecorder()
	p := New(AccountSetupRequired, "")
	p.Offers = map[string]string{"detail": "x", "retryAfter": "y", "signIn": "/login"}
	Write(rec, p)
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["detail"]; ok {
		t.Errorf("detail from an offer: %s", rec.Body)
	}
	if _, ok := got["retryAfter"]; ok {
		t.Errorf("retryAfter from an offer: %s", rec.Body)
	}
	if got["signIn"] != "/login" {
		t.Errorf("an offer lost: %s", rec.Body)
	}
}
