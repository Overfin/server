package previews

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
)

// A short fault of the machine (ffmpeg failing on every file for a few
// minutes: a full disk) stops the pass at three failures in a row, and no
// file is recorded as failed: the next pass makes them all. A file that
// fails in two passes is recorded.
func TestKeeperStopsAtFailuresInARow(t *testing.T) {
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
	ff := testVideo(t, filepath.Join(mediaDir, "v0.mkv"), 12)
	data, _ := os.ReadFile(filepath.Join(mediaDir, "v0.mkv"))
	var list fakeFiles
	for i, id := range []string{"1", "2", "3", "4"} {
		name := filepath.Join(mediaDir, "v"+id+".mkv")
		writeFile(t, name, append(slices.Clone(data), bytes.Repeat([]byte{'x'}, i+1)...))
		list = append(list, fakeFile(strings.Repeat(id, 32), name))
	}
	// ffmpeg failing as a full disk would have it, counting its runs.
	runs := filepath.Join(dir, "runs")
	broken := filepath.Join(dir, "ffmpeg")
	writeFile(t, broken, []byte("#!/bin/sh\necho run >> "+runs+"\necho 'No space left on device' >&2\nexit 1\n"))
	os.Chmod(broken, 0o700)

	st, _ := NewStore(filepath.Join(dir, "previews"))
	now := time.Now()
	k := &Keeper{Store: st, DB: db, Format: Format{Width: 320, Columns: 10, Rows: 10, IntervalMs: 5000, Quality: 80},
		Files: list.list, Libraries: func(context.Context) (files.Libraries, error) { return files.NewLibraries([]string{mediaDir}), nil },
		Every: time.Hour, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		On:    func(context.Context) (bool, error) { return true, nil },
		Maker: Maker{FFmpeg: broken, Busy: func() bool { return false }}, now: func() time.Time { return now }}
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(runs); strings.Count(string(b), "run") != 3 {
		t.Errorf("ffmpeg ran %d times, not stopped at 3", strings.Count(string(b), "run"))
	}
	if failed, _ := db.PreviewsFailedSince(ctx, now.Add(-time.Hour)); len(failed) != 0 {
		t.Fatalf("%d files recorded as failed for the machine's fault", len(failed))
	}

	// The fault gone: every file made.
	k.Maker.FFmpeg, now = ff, now.Add(10*time.Minute)
	if err := k.pass(ctx); err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		if _, _, ok := k.ForVersion(ctx, f.ItemID, f.SourceID); !ok {
			t.Errorf("%s not made", f.Path)
		}
	}

	// A file failing in two passes is its own fault: recorded.
	bad := filepath.Join(mediaDir, "bad.mkv")
	writeFile(t, bad, append([]byte{0x1a, 0x45, 0xdf, 0xa3}, bytes.Repeat([]byte{7}, 5000)...))
	k.Files = append(list, fakeFile(strings.Repeat("5", 32), bad)).list
	for range 2 {
		now = now.Add(10 * time.Minute)
		if err := k.pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if failed, _ := db.PreviewsFailedSince(ctx, now.Add(-time.Hour)); len(failed) != 1 {
		t.Errorf("failed twice: %v", failed)
	}
}

// fakeFile is a listed version whose item and source IDs are id.
func fakeFile(id, path string) media.VideoFile {
	return media.VideoFile{ItemID: id, SourceID: id, Path: path}
}
