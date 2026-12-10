package store

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/msfp-io/msfp-go"
)

func peerKeys(t *testing.T, s *Store, peer string) []string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `SELECT title_key FROM peer_titles WHERE peer_id = ? ORDER BY title_key`, peer)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		rows.Scan(&k)
		keys = append(keys, k)
	}
	return keys
}

// A paired server's TheTVDB series whose TMDB ID changes takes its
// episodes with it (they were judged by the former series' age), in a
// whole reading and in a reading of changes (the series alone); its other
// titles stay as they are.
func TestPeerSeriesRekeyed(t *testing.T) {
	ctx := context.Background()
	whole := func(s *Store, peer, tmdb string) {
		w := PeerReading()
		if err := s.MSFP().Update(ctx, func(tx msfp.Tx) error {
			rt := tx.(msfp.ReadingTx)
			if err := rt.StagePeerTitles(peer, w, []msfp.Title{
				&msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: "series/tvdb/9/s1/e1", Kind: "episode", Libraries: []string{"x"}}, IDs: map[string]string{"tmdb": "5555"}},
				&msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: "series/tvdb/9", Kind: "series", Libraries: []string{"x"}}, IDs: map[string]string{"tmdb": tmdb}},
				&msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: "series/tmdb/300", Kind: "series", Libraries: []string{"x"}}},
				&msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: "series/tmdb/300/e7777", Kind: "episode", Libraries: []string{"x"}}},
			}); err != nil {
				return err
			}
			return rt.CommitReading(peer, w)
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("whole", func(t *testing.T) {
		s := openTest(t)
		p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{4}, 32), "https://a.example.org", "A", nil)
		s.SetPeerWants(ctx, p.ID, []PeerLibrary{{ID: "x", Name: "x"}})
		whole(s, p.ID, "100")
		whole(s, p.ID, "200")
		if got := peerKeys(t, s, p.ID); !slices.Equal(got, []string{"series/tmdb/200", "series/tmdb/200/e5555", "series/tmdb/300", "series/tmdb/300/e7777"}) {
			t.Errorf("%q", got)
		}
	})
	t.Run("changes", func(t *testing.T) {
		s := openTest(t)
		p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{4}, 32), "https://a.example.org", "A", nil)
		s.SetPeerWants(ctx, p.ID, []PeerLibrary{{ID: "x", Name: "x"}})
		whole(s, p.ID, "100")
		r := PeerReading()
		if err := s.PutPeerTitles(ctx, p.ID, r, []PeerTitle{{Key: "series/tvdb/9", Kind: "series", Library: "x", IDs: map[string]string{"tmdb": "200"}}}); err != nil {
			t.Fatal(err)
		}
		got := peerKeys(t, s, p.ID)
		if !slices.Equal(got, []string{"series/tmdb/200", "series/tmdb/200/e5555", "series/tmdb/300", "series/tmdb/300/e7777"}) {
			t.Errorf("%q", got)
		}
	})
}
