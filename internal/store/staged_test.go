package store

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/msfp-io/msfp-go"
)

// A whole-list reading staged page by page (msfp.ReadingTx): what was
// kept stays until its commit, which replaces it whole; one dropped
// leaves nothing; the count is what peer_titles holds.
func TestStagedReading(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	p, _ := s.AddPeer(ctx, bytes.Repeat([]byte{5}, 32), "https://a.example.org", "A", nil)
	if err := s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "movie/tmdb/1", Kind: "movie", Library: "x"}}); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		var n int
		if err := s.MSFP().Read(ctx, func(tx msfp.Tx) error {
			var err error
			n, err = tx.(msfp.ReadingTx).CountPeerTitles(p.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	stage := func(reading int64, from, to int) {
		var page []msfp.Title
		for i := from; i < to; i++ {
			page = append(page, &msfp.VideoTitle{TitleCommon: msfp.TitleCommon{Key: fmt.Sprintf("movie/tmdb/%d", 100+i), Kind: "movie", Libraries: []string{"x"}},
				Copies: testCopies([]string{"en"}, nil)})
		}
		if err := s.MSFP().Update(ctx, func(tx msfp.Tx) error {
			return tx.(msfp.ReadingTx).StagePeerTitles(p.ID, reading, page)
		}); err != nil {
			t.Fatal(err)
		}
	}
	update := func(fn func(msfp.ReadingTx) error) {
		if err := s.MSFP().Update(ctx, func(tx msfp.Tx) error { return fn(tx.(msfp.ReadingTx)) }); err != nil {
			t.Fatal(err)
		}
	}

	// Dropped: nothing staged comes in, what was kept stays.
	r := PeerReading()
	stage(r, 0, 3)
	if n := count(); n != 1 {
		t.Fatalf("staged pages counted before their commit: %d", n)
	}
	update(func(tx msfp.ReadingTx) error { return tx.DropStaged(p.ID) })
	update(func(tx msfp.ReadingTx) error { return tx.CommitReading(p.ID, r) })
	if n := count(); n != 0 {
		t.Fatalf("a dropped reading's commit: %d kept, want 0 (an empty whole list)", n)
	}

	// Committed, over more than one of its pages: the titles replace
	// those kept, and nothing stays staged.
	s.SetPeerTitles(ctx, p.ID, []PeerTitle{{Key: "movie/tmdb/1", Kind: "movie", Library: "x"}})
	r = PeerReading()
	stage(r, 0, stagedPage)
	stage(r, stagedPage, stagedPage+7)
	if n := count(); n != 1 {
		t.Fatalf("staged pages counted before their commit: %d", n)
	}
	update(func(tx msfp.ReadingTx) error { return tx.CommitReading(p.ID, r) })
	if n := count(); n != stagedPage+7 {
		t.Fatalf("committed: %d kept, want %d", n, stagedPage+7)
	}
	var staged int
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM peer_titles_staged`).Scan(&staged)
	if staged != 0 {
		t.Fatalf("%d titles left staged after the commit", staged)
	}

	// The peer gone: its staged titles go with it.
	stage(PeerReading(), 0, 2)
	s.DeletePeer(ctx, p.ID)
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM peer_titles_staged`).Scan(&staged)
	if staged != 0 {
		t.Fatalf("%d staged titles outlived their peer", staged)
	}
}
