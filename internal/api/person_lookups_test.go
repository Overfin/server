package api_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/tmdb"
)

type countingPeople struct {
	fakePeople
	calls int
}

func (c *countingPeople) Person(ctx context.Context, id int) (*tmdb.PersonFull, error) {
	c.calls++
	return c.fakePeople.Person(ctx, id)
}

// Person pages ask TMDB within the account's lookups, as title pages do:
// made-up person IDs can't have this server flood TMDB.
func TestPersonLookupsLimited(t *testing.T) {
	src := &countingPeople{}
	srv, _ := newServerWith(t, options{tmdb: src, lookups: &api.AccountLimiter{PerMinute: 5}})
	for i := range 20 {
		if code, _ := getAs(t, srv, subject, fmt.Sprintf("/api/v1/people/person_tmdb_%d", 5000+i)); code != 404 {
			t.Fatalf("code %d", code)
		}
	}
	if src.calls != 5 {
		t.Errorf("TMDB asked %d times for 20 made-up people; want the 5 a minute allowed", src.calls)
	}
}
