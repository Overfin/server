package delivery

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a log's output, written from the runs' goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// scriptFFmpeg is an ffmpeg that runs body (sh).
func scriptFFmpeg(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A run that fails by itself is logged once, at warning level: what it
// made, how it ended, and the end of what ffmpeg said, nothing in it that
// could carry a secret; its segments are refused busy.
func TestFFmpegMakerLogsFailedRun(t *testing.T) {
	m, o := ffmpegSetup(t)
	var log syncBuffer
	m.Logger = slog.New(slog.NewTextHandler(&log, nil))
	m.FFmpeg = scriptFFmpeg(t, `cat >&2 <<'END'
[https @ 0x55d0c0ffee00] Opening 'https://bob:s3cret@peer.example/media/f.mkv?ticket=TICKETVALUE' for reading
Authorization: Bearer abc.def.ghi
[aost#0:1 @ 0x55d0c0ffee10] Unknown encoder 'libfdk_aac'
[aost#0:1 @ 0x55d0c0ffee10] Error selecting an encoder
Error opening output file s%d.ts?token=TICKETVALUE.
END
exit 8`)
	o.Video = &VideoOrder{Codec: "h264", MaxHeight: 240, MaxBitrate: 500_000}
	o.Audio = &AudioOrder{Index: 1, Codec: "aac", Channels: 2}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	if _, err := m.Segment(context.Background(), made.ID, "0.ts"); AsRefusal(err) == nil || AsRefusal(err).Why != "maker-failed" {
		t.Fatalf("segment: %v", err)
	}
	got := log.String()
	t.Log(got)
	if strings.Count(got, "delivery: ffmpeg failed") != 1 {
		t.Fatalf("logged:\n%s", got)
	}
	for _, want := range []string{"level=WARN", "run=transcode", "video=libx264", "audio=libfdk_aac", "on=processor",
		"from_segment=0", `exit="exit status 8"`, "Unknown encoder 'libfdk_aac'", "Error selecting an encoder",
		"https://peer.example/media/f.mkv", "Error opening output file s%d.ts"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, secret := range []string{"bob", "s3cret", "TICKETVALUE", "abc.def.ghi", "0x55d0c0ffee"} {
		if strings.Contains(got, secret) {
			t.Errorf("logged %q", secret)
		}
	}
}

// A run Overfin stops itself (a restart elsewhere, the delivery stopped)
// isn't logged as failed, whatever it said before.
func TestFFmpegMakerOwnStopsNotLogged(t *testing.T) {
	m, o := ffmpegSetup(t)
	var log syncBuffer
	m.Logger = slog.New(slog.NewTextHandler(&log, nil))
	m.FFmpeg = scriptFFmpeg(t, "echo 'something went wrong' >&2\nexec sleep 60")
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	// A segment far ahead: the run is killed, another started there.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := m.Segment(ctx, made.ID, "8.ts"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("segment 8: %v", err)
	}
	if err := m.Stop(context.Background(), made.ID); err != nil {
		t.Fatal(err)
	}
	if got := log.String(); strings.Contains(got, "ffmpeg failed") {
		t.Fatalf("logged:\n%s", got)
	}
}

// The encoders Overfin asks for are libfdk_aac among them; those an
// ffmpeg lacks are found from its own list.
func TestMissingEncoders(t *testing.T) {
	if !slices.Contains(RequiredEncoders(), "libfdk_aac") || !slices.Contains(RequiredEncoders(), "libx264") {
		t.Fatalf("required: %v", RequiredEncoders())
	}
	list := "Encoders:\n V..... = Video\n A..... = Audio\n ------\n"
	for _, e := range RequiredEncoders() {
		if e != "libfdk_aac" && e != "libsvtav1" {
			list += " A....D " + e + "              some encoder\n"
		}
	}
	list += " A....D aac                  AAC (Advanced Audio Coding)\n"
	ff := scriptFFmpeg(t, "cat <<'END'\n"+list+"END")
	missing, err := MissingEncoders(context.Background(), ff)
	if err != nil || !slices.Equal(missing, []string{"libfdk_aac", "libsvtav1"}) {
		t.Fatalf("missing %v, %v", missing, err)
	}
	if _, err := MissingEncoders(context.Background(), scriptFFmpeg(t, "exit 1")); err == nil {
		t.Fatal("a failed listing: no error")
	}
	if _, err := MissingEncoders(context.Background(), scriptFFmpeg(t, "echo nothing")); err == nil {
		t.Fatal("an empty listing: no error")
	}
}
