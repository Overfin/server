package personal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/overfin/server/internal/store"
)

func hostileServe(t *testing.T, h func(q map[string][]string) []any) *Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"Items": h(r.URL.Query())})
	}))
	t.Cleanup(srv.Close)
	jf, err := NewServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return jf
}

func hostileID(n int) string { return fmt.Sprintf("%032x", n) }

// Another server's episode numbers (-1, 123456): only keys Overfin reads
// are copied, never a row nothing finds again.
func TestCopiedKeysReadable(t *testing.T) {
	neg, big, one := -1, 123456, 1
	jf := hostileServe(t, func(q map[string][]string) []any {
		if q["ids"] != nil {
			return []any{map[string]any{"Id": hostileID(9), "Type": "Series", "ProviderIds": map[string]string{"Tmdb": "1399"}}}
		}
		if q["isPlayed"] == nil {
			return nil
		}
		return []any{
			map[string]any{"Id": hostileID(1), "Type": "Episode", "SeriesId": hostileID(9), "ParentIndexNumber": neg, "IndexNumber": one, "UserData": map[string]any{"Played": true}},
			map[string]any{"Id": hostileID(2), "Type": "Episode", "SeriesId": hostileID(9), "ParentIndexNumber": one, "IndexNumber": big, "UserData": map[string]any{"Played": true}},
		}
	})
	states, _, err := FromServer(context.Background(), jf, Auth{DeviceID: "d"}, "u")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range states {
		if _, ok := store.ParseTitleKey(s.Title); !ok {
			t.Errorf("invalid key passed on: %q", s.Title)
		}
	}
}

// A series looked up that another server answers with a film: its TMDB
// ID isn't taken for a show's (episodes marked on another series).
func TestShowLookupSeriesOnly(t *testing.T) {
	one := 1
	jf := hostileServe(t, func(q map[string][]string) []any {
		if q["ids"] != nil {
			return []any{map[string]any{"Id": hostileID(9), "Type": "Movie", "ProviderIds": map[string]string{"Tmdb": "949"}}}
		}
		if q["isPlayed"] == nil {
			return nil
		}
		return []any{map[string]any{"Id": hostileID(1), "Type": "Episode", "SeriesId": hostileID(9), "ParentIndexNumber": one, "IndexNumber": one, "UserData": map[string]any{"Played": true}}}
	})
	states, _, err := FromServer(context.Background(), jf, Auth{DeviceID: "d"}, "u")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range states {
		if s.Title == "series/tmdb/949/s1/e1" {
			t.Errorf("film 949's ID used as a series key: %q", s.Title)
		}
	}
}

// A server sending more items a page than asked is refused: the limit
// counts what it sends, not its pages.
func TestCopyLimitCountsItems(t *testing.T) {
	jf := hostileServe(t, func(q map[string][]string) []any {
		if q["isPlayed"] == nil {
			return nil
		}
		start, _ := strconv.Atoi(q["startIndex"][0])
		if start >= 4*pageSize {
			return nil
		}
		var out []any
		for i := 0; i < 30_000; i++ {
			n := start*1_000_000 + i
			out = append(out, map[string]any{"Id": hostileID(n), "Type": "Movie",
				"ProviderIds": map[string]string{"Tmdb": strconv.Itoa(n + 1)}, "UserData": map[string]any{}})
		}
		return out
	})
	states, _, err := FromServer(context.Background(), jf, Auth{DeviceID: "d"}, "u")
	if err == nil && len(states) > copyLimit {
		t.Errorf("kept %d states, above copyLimit %d", len(states), copyLimit)
	}
}
