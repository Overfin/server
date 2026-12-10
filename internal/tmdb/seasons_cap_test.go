package tmdb

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A long daily show's seasons: ten in one answer are past maxResponse.
// Asked in halves then, every season is read, rather than the series
// failing on every pass.
func TestSeasonsPastTheCapInHalves(t *testing.T) {
	episodes := func(s int) string {
		var eps []string
		for e := 1; e <= 200; e++ {
			eps = append(eps, fmt.Sprintf(`{"id":%d,"episode_number":%d,"season_number":%d,"name":"Episode %d","air_date":"2010-01-01","overview":"%s"}`,
				s*1000+e, e, s, e, strings.Repeat("x", 2000)))
		}
		return strings.Join(eps, ",")
	}
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		var b strings.Builder
		b.WriteString(`{"id":1`)
		for _, part := range strings.Split(r.URL.Query().Get("append_to_response"), ",") {
			var s int
			fmt.Sscanf(part, "season/%d", &s)
			fmt.Fprintf(&b, `,"season/%d":{"season_number":%d,"name":"Season %d","episodes":[%s]}`, s, s, s, episodes(s))
		}
		b.WriteString("}")
		io.WriteString(w, b.String())
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/3", testToken)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Seasons(context.Background(), 1, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	if err != nil || len(got) != 10 {
		t.Fatalf("%d seasons, %v", len(got), err)
	}
	if asked < 3 {
		t.Errorf("%d requests: the answer wasn't past the cap", asked)
	}
}
