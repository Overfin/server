package files

import (
	"context"
	"io/fs"
	"syscall"
	"time"

	"github.com/overfin/server/internal/store"
)

// Cache keeps each version's fingerprint (store.PreviewFile, the table
// the seek-bar previews started), taken again only when the file's
// size, time, inode or change time changes: a file replaced by another
// of the same size and time has a new inode, or a new change time. The
// previews and the copies share it: a file is fingerprinted once for both.
type Cache struct {
	DB Store
}

// Fingerprint is the fingerprint of f, the file of a version (item and
// source IDs): the one kept while its size, time (seconds), inode and
// change time haven't changed, else taken again and kept, seen now. A row
// from before migration 181 (no inode) is trusted on size and time once,
// and given the inode and change time.
func (c Cache) Fingerprint(ctx context.Context, itemID, sourceID string, f *File, now time.Time) (string, error) {
	kept, ok, err := c.DB.PreviewFileOf(ctx, itemID, sourceID)
	if err != nil {
		return "", err
	}
	pf := store.PreviewFile{ItemID: itemID, SourceID: sourceID, Size: f.Info.Size(), Modified: f.Info.ModTime().Unix()}
	pf.Inode, pf.Changed = identity(f.Info)
	if ok && kept.Size == pf.Size && kept.Modified == pf.Modified {
		switch {
		case kept.Inode == pf.Inode && kept.Changed == pf.Changed:
			return kept.Fingerprint, nil // unchanged: nothing written
		case kept.Inode == 0 && kept.Changed == 0:
			pf.Fingerprint = kept.Fingerprint // from before 181: filled in
			return kept.Fingerprint, c.DB.SetPreviewFile(ctx, pf, now)
		}
	}
	fp, err := Fingerprint(f)
	if err != nil {
		return "", err
	}
	pf.Fingerprint = fp
	return fp, c.DB.SetPreviewFile(ctx, pf, now)
}

// identity is a file's inode and change time (nanoseconds); zeros when
// the system doesn't say.
func identity(info fs.FileInfo) (inode uint64, changed int64) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}
	return st.Ino, st.Ctim.Nano()
}
