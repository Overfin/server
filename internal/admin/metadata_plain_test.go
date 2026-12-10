package admin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// An edited name or overview is kept as plain text, as TMDB's are
// (SECURITY.md rule 15): no control characters, direction overrides,
// invisible characters, markup, nor (a name) line breaks.
func TestMetadataEditsPlain(t *testing.T) {
	ctx := context.Background()
	_, b, db, _ := signedInPanel(t)
	if _, err := db.SetLanguages(ctx, []string{"en-US"}, "en-US"); err != nil {
		t.Fatal(err)
	}
	for field, value := range map[string]string{
		"name":     "Evil\u202egnp.exe\x07\u200b<img src=x onerror=alert(1)>\nline2",
		"overview": "First\u202e line.\x07 <b>Bold</b>",
	} {
		v, _ := json.Marshal(value)
		if rec := b.do("PUT", "/admin/api/metadata/movie/603", `{"field":"`+field+`","language":"en-US","value":`+string(v)+`}`, nil); rec.Code != 204 {
			t.Fatalf("%s: %d %s", field, rec.Code, rec.Body)
		}
	}
	edits, _ := db.TitleEdits(ctx, "movie", "603")
	if len(edits) != 2 {
		t.Fatalf("edits: %+v", edits)
	}
	for _, e := range edits {
		if strings.ContainsAny(e.Value, "\u202e\x07\u200b<>") || (e.Field == "name" && strings.Contains(e.Value, "\n")) {
			t.Errorf("%s kept as %q", e.Field, e.Value)
		}
	}
}
