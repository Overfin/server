package previews

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

// A Make error that has nothing to do with the file (ffmpeg couldn't be
// started: no such program, out of processes or memory) fails the pass,
// tried again soon: no file waits a week for it.
func TestKeeperFailureNotTheFiles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	box, err := seal.New(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, filepath.Join(dir, "overfin.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mediaDir := filepath.Join(dir, "media")
	// Sniffed as MPEG program stream: past the not-a-video check.
	writeFile(t, filepath.Join(mediaDir, "a.mpg"), append([]byte{0, 0, 1, 0xba}, bytes.Repeat([]byte{1}, 5000)...))
	writeFile(t, filepath.Join(mediaDir, "b.mpg"), append([]byte{0, 0, 1, 0xba}, bytes.Repeat([]byte{2}, 5000)...))
	list := fakeFiles{
		{ItemID: "11111111111111111111111111111111", SourceID: "11111111111111111111111111111111", Path: filepath.Join(mediaDir, "a.mpg")},
		{ItemID: "22222222222222222222222222222222", SourceID: "22222222222222222222222222222222", Path: filepath.Join(mediaDir, "b.mpg")},
	}
	st, _ := NewStore(filepath.Join(dir, "previews"))
	now := time.Now()
	k := &Keeper{Store: st, DB: db, Format: Default,
		Files: list.list, Libraries: func(context.Context) (files.Libraries, error) { return files.NewLibraries([]string{mediaDir}), nil },
		Every: time.Hour, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		On:    func(context.Context) (bool, error) { return true, nil },
		Maker: Maker{FFmpeg: filepath.Join(dir, "no-ffmpeg-here"), Busy: func() bool { return false }}, now: func() time.Time { return now }}
	if err := k.pass(ctx); err == nil {
		t.Error("the pass didn't fail")
	}
	if failed, _ := db.PreviewsFailedSince(ctx, now.Add(-time.Hour)); len(failed) != 0 {
		t.Fatalf("ffmpeg never ran, yet %d files are recorded as failed and wait a week", len(failed))
	}
}
