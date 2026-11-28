package api

import (
	"testing"

	"github.com/overfin/server/internal/store"
)

// A season with some of its episodes is partly there; a specials season with
// any is there: specials are extras.
func TestSpecialsSeasonAvailability(t *testing.T) {
	for _, c := range []struct {
		ref         store.TitleRef
		have, aired int
		want        string
	}{
		{store.TitleRef{Kind: "season", Season: 4}, 21, 22, "partiallyAvailable"},
		{store.TitleRef{Kind: "season", Season: 4}, 22, 22, "available"},
		{store.TitleRef{Kind: "season", Season: 0}, 2, 10, "available"},
		{store.TitleRef{Kind: "season", Season: 0}, 0, 10, "missing"},
		{store.TitleRef{Kind: "series"}, 2, 10, "partiallyAvailable"},
	} {
		if got := availability(&store.TitleInfo{Ref: c.ref, Have: c.have, Aired: c.aired}); got != c.want {
			t.Errorf("%+v %d/%d: %s, want %s", c.ref, c.have, c.aired, got, c.want)
		}
	}
}
