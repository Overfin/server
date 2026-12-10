package store

import (
	"bytes"
	"context"
	"testing"

	"github.com/msfp-io/msfp-go"
)

// A group member's libraries are read because the group shows them
// (msfp-go reads them unticked: Wanted is false); the reading ends with
// CommitReading and PutPeer in one transaction. PutPeer dropped every
// title of a library not ticked: a group member's titles went as soon
// as they were kept, and its libraries had no menu entry.
func TestGroupShownTitlesKept(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{7}, 32), "https://g.example.org", "G", nil)
	s.SetPeerState(ctx, p.ID, PeerTheirs, PeerPaired)
	// Its libraries as theirLibraries keeps them: listed, none ticked.
	if err := s.changePeer(ctx, p.ID, func(r *msfp.PeerRecord) {
		r.NotByHand = true
		r.Groups = []string{"grp1"}
		r.Wants = []msfp.WantedLibrary{{ID: "glib", Name: "Films"}}
	}); err != nil {
		t.Fatal(err)
	}
	reading := PeerReading()
	if err := s.MSFP().Update(ctx, func(tx msfp.Tx) error {
		return tx.(msfp.ReadingTx).StagePeerTitles(p.ID, reading, []msfp.Title{
			&msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: "movie/tmdb/33", Kind: "movie", Libraries: []string{"glib"}}, Copies: testCopies([]string{"en"}, nil)},
		})
	}); err != nil {
		t.Fatal(err)
	}
	// The reading's last Update, as msfp-go v0.13.0 reading.go writes it.
	if err := s.MSFP().Update(ctx, func(tx msfp.Tx) error {
		q, err := tx.Peer(p.ID)
		if err != nil {
			return err
		}
		if err := tx.(msfp.ReadingTx).CommitReading(p.ID, reading); err != nil {
			return err
		}
		q.CatalogRead = msfp.CatalogRead{Seq: 5, Wants: []string{"glib"}}
		return tx.PutPeer(*q)
	}); err != nil {
		t.Fatal(err)
	}
	src, err := s.PeerSources(ctx, "movie/tmdb/33", false)
	if err != nil || len(src) != 1 {
		t.Fatalf("a group member's title, read: %d sources, %v", len(src), err)
	}
	var menu int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM peer_wants WHERE peer_id = ? AND library_id = 'glib'`, p.ID).Scan(&menu); err != nil || menu != 1 {
		t.Fatalf("a group member's library in the menu: %d, %v", menu, err)
	}
	// No longer read (the last reading's list cleared, as unticking or a
	// group's end does): its titles go at once.
	if err := s.changePeer(ctx, p.ID, func(r *msfp.PeerRecord) { r.CatalogRead = msfp.CatalogRead{} }); err != nil {
		t.Fatal(err)
	}
	if src, err := s.PeerSources(ctx, "movie/tmdb/33", false); err != nil || len(src) != 0 {
		t.Fatalf("a library no longer read: %d sources, %v", len(src), err)
	}
}
