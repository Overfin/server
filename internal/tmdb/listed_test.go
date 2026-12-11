package tmdb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A broken answer listing thousands of titles keeps a page's worth.
func TestListsKeepAPage(t *testing.T) {
	results := func(multi bool) string {
		var rs []string
		for i := 1; i <= 5000; i++ {
			mt := ""
			if multi {
				mt = `"media_type":"movie",`
			}
			rs = append(rs, fmt.Sprintf(`{%s"id":%d,"title":"Film %d","original_title":"Film %d","release_date":"2010-01-01"}`, mt, i, i, i))
		}
		return strings.Join(rs, ",")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"page":1,"total_pages":1,"results":[%s]}`, results(strings.HasSuffix(r.URL.Path, "/multi")))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p, err := c.Discover(ctx, "popular", "movie", 1)
	if err != nil || len(p.Titles) != maxListed {
		t.Errorf("list: %d titles, %v", len(p.Titles), err)
	}
	found, err := c.SearchKind(ctx, "movie", "film", 0)
	if err != nil || len(found) != maxListed {
		t.Errorf("search by kind: %d titles, %v", len(found), err)
	}
	titles, _, err := c.Search(ctx, "film")
	if err != nil || len(titles) != maxListed {
		t.Errorf("search: %d titles, %v", len(titles), err)
	}
}
