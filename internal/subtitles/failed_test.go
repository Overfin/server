package subtitles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stretch ffmpeg failed to read is ErrFailed with how it ended and the
// end of what it said, redacted, for the log.
func TestRunFFmpegFailedSaysWhy(t *testing.T) {
	ff := filepath.Join(t.TempDir(), "ffmpeg")
	script := "#!/bin/sh\necho \"[matroska @ 0x55d0] Opening 'http://peer.example/f.mkv?ticket=TICKETVALUE'\" >&2\necho 'Invalid data found' >&2\nexit 1\n"
	if err := os.WriteFile(ff, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(ff)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = runFFmpeg(context.Background(), ff, nil, f, 1<<10)
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("got %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "exit status 1") || !strings.Contains(msg, "Invalid data found") ||
		!strings.Contains(msg, "http://peer.example/f.mkv") || strings.Contains(msg, "TICKETVALUE") {
		t.Fatalf("got %q", msg)
	}
}
