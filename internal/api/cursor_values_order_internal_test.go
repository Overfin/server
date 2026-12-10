package api

import (
	"net/http/httptest"
	"testing"

	"github.com/overfin/server/internal/cursor"
)

// Rule 56: a cursor used with another query is refused. Two queries that
// differ only in the order of a repeated parameter's values give the same
// binding, while the handler reads the first value (q.Get): a cursor made
// for "ascending" is accepted for "descending", one made for library A
// for library B.
func TestCursorBindsValuesInOrder(t *testing.T) {
	key := make([]byte, 32)
	for _, pair := range [][2]string{
		{"/api/v1/titles?kind=movie&order=asc&order=desc", "/api/v1/titles?kind=movie&order=desc&order=asc"},
		{"/api/v1/titles?kind=movie&library=lib_A&library=lib_B", "/api/v1/titles?kind=movie&library=lib_B&library=lib_A"},
	} {
		ra, rb := httptest.NewRequest("GET", pair[0], nil), httptest.NewRequest("GET", pair[1], nil)
		qa, okA := listQuery(ra.URL.Query())
		qb, okB := listQuery(rb.URL.Query())
		if !okA || !okB {
			t.Logf("listQuery refused one of %v (ok %v %v)", pair, okA, okB)
		}
		c, _ := cursor.Encode(key, cursorBinding(ra, "prof1"), []byte("50"))
		if _, err := cursor.Decode(key, cursorBinding(rb, "prof1"), c); err == nil {
			t.Errorf("cursor of %q accepted for %q (descending %v vs %v, library %q vs %q)",
				pair[0], pair[1], qa.Descending, qb.Descending, qa.LibraryID, qb.LibraryID)
		}
	}
}
