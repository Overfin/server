package subtitles

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// A subtitle file in another code page keeps every line (Windows-1250's ť
// is 0x9D, a byte Windows-1252 lacks: ffmpeg dropped its line), and one
// in UTF-16 without a byte order mark is read as such.
func TestSubtitleFilesRecoded(t *testing.T) {
	r := Reader{FFmpeg: ffmpegOrSkip(t)}
	ctx := context.Background()
	dir := t.TempDir()
	read := func(name string, body []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
		f, size := open(t, p)
		out, err := r.Stretch(ctx, f, size, Track{External: true, Format: "subrip"}, 0, 10, 1<<20)
		if err != nil {
			t.Fatal(name, err)
		}
		return string(out)
	}

	czech := read("cs.srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nLe\x9Ds\n\n2\n00:00:03,000 --> 00:00:04,000\nD\xe9j\xe0 vu\n"))
	if !strings.Contains(czech, "Le\ufffds") || !strings.Contains(czech, "Déjà vu") {
		t.Errorf("Windows-1250: %q", czech)
	}

	text := "1\n00:00:01,000 --> 00:00:02,000\nDéjà vu, ђ\n"
	var le []byte
	for _, u := range utf16.Encode([]rune(text)) {
		le = append(le, byte(u), byte(u>>8))
	}
	if got := read("utf16.srt", le); !strings.Contains(got, "Déjà vu, ђ") {
		t.Errorf("UTF-16: %q", got)
	}

	if got := read("utf8.srt", []byte(text)); !strings.Contains(got, "Déjà vu, ђ") {
		t.Errorf("UTF-8: %q", got)
	}
}
