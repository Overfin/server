package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/overfin/server/internal/store"
)

// failingOnce fails the first write of a change.
type failingOnce struct {
	Store
	done bool
}

func (f *failingOnce) WriteIndex(ctx context.Context, w store.IndexWrite) error {
	if !f.done {
		f.done = true
		return errors.New("disk I/O error")
	}
	return f.Store.WriteIndex(ctx, w)
}

// A film moved between folders, its change's write failing: nothing is
// written, the change is kept for another try, and that try finds the
// film's file where it went, its item kept.
func TestFailedWriteKeptWhole(t *testing.T) {
	ctx := context.Background()
	b, st := setup(t)
	dir := t.TempDir()
	heat := realFile(t, dir, "Heat (1995)/Heat (1995) Bluray-1080p.mkv", "the film heat")
	b.Changed(ctx, changeIn(dir, []string{"Heat (1995)"}, heat))
	rows, _ := st.IndexFiles(ctx, "", "")
	before := rows[heat.Path()]
	fingerprinted(t, st, dir, heat, before.ItemID, before.SourceID)
	moved := realFile(t, dir, "Heat 1995/Heat (1995) Bluray-1080p.mkv", "the film heat")
	os.RemoveAll(filepath.Join(dir, "Heat (1995)"))
	b.DB = &failingOnce{Store: st}
	b.Changed(ctx, changeIn(dir, []string{"Heat (1995)", "Heat 1995"}, moved))
	if rows, _ := st.IndexFiles(ctx, "", ""); len(rows) != 1 || rows[heat.Path()].ItemID != before.ItemID {
		t.Fatalf("after the failed write: %v", rows)
	}
	again := b.Again("lib")
	if len(again) != 2 {
		t.Fatalf("kept for another try: %v", again)
	}
	// The next whole walk tells the titles again.
	b.Changed(ctx, changeIn(dir, again, moved))
	rows, _ = st.IndexFiles(ctx, "", "")
	if len(rows) != 1 || rows[moved.Path()].ItemID != before.ItemID {
		t.Errorf("after another try: %v, want the film's item %.8s", rows, before.ItemID)
	}
	if again := b.Again("lib"); len(again) != 0 {
		t.Errorf("still kept: %v", again)
	}
}
