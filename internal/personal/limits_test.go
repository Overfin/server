package personal

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A history of exactly copyLimit watched items (200 full pages) is within
// the bound.
func TestCopyLimitExact(t *testing.T) {
	jf := hostileServe(t, func(q map[string][]string) []any {
		if q["isPlayed"] == nil {
			return nil
		}
		start, _ := strconv.Atoi(q["startIndex"][0])
		var page []any
		for i := start; i < min(start+pageSize, copyLimit); i++ {
			page = append(page, map[string]any{"Id": hostileID(i + 1), "Type": "Movie",
				"ProviderIds": map[string]string{"Tmdb": strconv.Itoa(i + 1)}, "UserData": map[string]any{"Played": true}})
		}
		return page
	})
	states, _, err := FromServer(context.Background(), jf, Auth{DeviceID: "d"}, "u")
	if errors.Is(err, ErrTooMuch) {
		t.Fatalf("exactly %d items refused as too many", copyLimit)
	}
	if err != nil || len(states) != copyLimit {
		t.Fatalf("got %d states, %v", len(states), err)
	}
}

// Another server's impossible dates and counts don't go in: a last play
// in the year 9999 (kept by the merge's max, it would head the history
// until the title is played again) and a negative play count.
func TestImplausibleUserData(t *testing.T) {
	jf := hostileServe(t, func(q map[string][]string) []any {
		if q["isPlayed"] == nil {
			return nil
		}
		return []any{map[string]any{"Id": hostileID(1), "Type": "Movie", "ProviderIds": map[string]string{"Tmdb": "949"},
			"UserData": map[string]any{"Played": true, "PlayCount": -5, "LastPlayedDate": "9999-12-31T23:59:59Z"}}}
	})
	states, _, err := FromServer(context.Background(), jf, Auth{DeviceID: "d"}, "u")
	if err != nil || len(states) != 1 {
		t.Fatalf("%d states, %v", len(states), err)
	}
	s := states[0]
	if s.LastPlayedAt.After(time.Now().Add(24 * time.Hour)) {
		t.Errorf("last play in the future kept: %v", s.LastPlayedAt)
	}
	if s.PlayCount < 0 {
		t.Errorf("negative play count kept: %d", s.PlayCount)
	}
}

// What's kept of an item until the end of the copy is bounded, whatever
// the other server sends with it.
func TestKeptIsBounded(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	it := kept(item{Id: hostileID(1), Type: big, SeriesId: big,
		ProviderIds: map[string]string{"Tmdb": "949", "Imdb": big, big: "1"},
		UserData:    &userData{LastPlayedDate: big}})
	size := len(it.Id) + len(it.Type) + len(it.SeriesId) + len(it.UserData.LastPlayedDate)
	for k, v := range it.ProviderIds {
		size += len(k) + len(v)
	}
	if size > 200 || it.ProviderIds["Tmdb"] != "949" {
		t.Errorf("kept %d bytes: %+v", size, it.ProviderIds["Tmdb"])
	}
}
