package admin

import (
	"context"
	"testing"
)

// A valuation change refused (an unknown criterion) changes nothing: asking
// tastes was switched before the weights were checked.
func TestValuationRefusedChangesNothing(t *testing.T) {
	ctx := context.Background()
	_, b, db, _ := signedInPanel(t)
	before, _ := db.TastesAsked(ctx)
	body := `{"askTastes":` + map[bool]string{true: "false", false: "true"}[before] + `,"weights":{"no-such-criterion":5}}`
	if rec := b.do("PUT", "/admin/api/valuation", body, nil); rec.Code != 400 {
		t.Fatalf("an unknown criterion: %d %s", rec.Code, rec.Body)
	}
	if after, _ := db.TastesAsked(ctx); after != before {
		t.Error("refused, yet asking tastes switched")
	}
}
