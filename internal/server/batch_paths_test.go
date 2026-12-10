package server

import "testing"

// A batch's targets are refused where the gateway would refuse their path
// (rule 124): an escaped slash or backslash, a backslash, a control
// character.
func TestBatchableRefusesWhatTheGatewayDoes(t *testing.T) {
	for _, target := range []string{"/api/v1/t/a%2Fb", "/api/v1/t/a%2fb", "/api/v1/t/a%5Cb", "/api/v1/t/a%00b",
		"/api/v1/t/a%0Ab", "/api/v1/t/a\\b"} {
		if _, ok := batchable(target); ok {
			t.Errorf("%q taken", target)
		}
	}
	if _, ok := batchable("/api/v1/titles/abc?limit=5"); !ok {
		t.Error("a plain target refused")
	}
}
