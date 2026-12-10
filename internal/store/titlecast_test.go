package store

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The people in a library title's cast, or a paired server's (a trusted
// one's only, when asked): kept in step with the titles' casts (migration
// 167) as they change and go.
func TestPeopleInLibrary(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	now := time.Now()
	cast := func(ids ...string) []byte {
		var d TitleDetails
		for _, id := range ids {
			d.Cast = append(d.Cast, CastMember{TMDB: id, Name: "P" + id})
		}
		b, _ := json.Marshal(d)
		return b
	}
	s.PutCatalog(ctx, []CatalogItem{{ID: "00000000000000000000000000000001", Kind: "movie", Name: "Heat", SortName: "heat", TMDB: "949", LibraryID: "films"}}, 1)
	s.RefreshTitleKeys(ctx)
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "949", Name: "Heat"}, cast("1", "2"), now)
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "100", Name: "Nowhere"}, cast("3"), now)
	s.SetTitleDetails(ctx, Title{Kind: "series", TMDB: "1399", Name: "Held"}, cast("4"), now)
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{3}, 32), "https://a.example.org", "A", nil)
	s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "series/tmdb/1399", Kind: "series", Library: "x"}})
	s.SetPeerState(ctx, p.ID, PeerTheirs, PeerPaired)

	in := func(trustedOnly bool) string {
		t.Helper()
		got, err := s.PeopleInLibrary(ctx, []string{"1", "2", "3", "4", "5"}, trustedOnly)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, id := range []string{"1", "2", "3", "4", "5"} {
			if len(got[id]) > 0 {
				out += id
			}
		}
		return out
	}
	if got := in(false); got != "124" {
		t.Errorf("the library's and the paired server's casts: %s", got)
	}
	if got := in(true); got != "12" {
		t.Errorf("a server not trusted: %s", got)
	}
	s.SetTitleDetails(ctx, Title{Kind: "movie", TMDB: "949", Name: "Heat"}, cast("2"), now)
	if got := in(false); got != "24" {
		t.Errorf("a cast changed: %s", got)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM catalog_titles WHERE kind = 'series' AND tmdb = '1399'`); err != nil {
		t.Fatal(err)
	}
	if got := in(false); got != "2" {
		t.Errorf("a title gone: %s", got)
	}
	if got, err := s.PeopleInLibrary(ctx, nil, false); err != nil || len(got) != 0 {
		t.Errorf("nobody: %v %v", got, err)
	}
}
