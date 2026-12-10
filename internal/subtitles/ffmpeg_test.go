package subtitles

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// ffmpegOrSkip is ffmpeg's path, or skips the test without it.
func ffmpegOrSkip(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	return p
}

// make runs ffmpeg to make a test file.
func makeFile(t *testing.T, ffmpeg string, args ...string) {
	t.Helper()
	if out, err := exec.Command(ffmpeg, append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
}

const srtText = `1
00:00:01,000 --> 00:00:02,500
<i>First</i> line

2
00:00:05,000 --> 00:00:06,000
Second

3
00:00:12,200 --> 00:00:14,000
Third, much later
`

const assText = `[Script Info]
ScriptType: v4.00+
PlayResX: 384
PlayResY: 288

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Default,Arial,16,&Hffffff,&Hffffff,&H0,&H0,0,0,0,0,100,100,0,0,1,1,0,2,10,10,10,0

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:00:03.00,0:00:04.00,Default,,0,0,0,,{\an8}Top sign
Dialogue: 0,0:00:07.00,0:00:08.50,Default,,0,0,0,,{\i1}Leaning{\i0}\Nplain
`

// cue is a WebVTT cue's times and plain text, to compare two outputs.
type cue struct{ start, end, text string }

var timing = regexp.MustCompile(`^(?:(\d+):)?(\d\d):(\d\d)\.(\d\d\d) --> (?:(\d+):)?(\d\d):(\d\d)\.(\d\d\d)`)
var tags = regexp.MustCompile(`<[^>]*>`)

func cuesOf(t *testing.T, vtt []byte) []cue {
	t.Helper()
	var out []cue
	blocks := strings.Split(strings.ReplaceAll(string(vtt), "\r\n", "\n"), "\n\n")
	for _, b := range blocks {
		lines := strings.Split(strings.Trim(b, "\n"), "\n")
		for i, l := range lines {
			if m := timing.FindStringSubmatch(l); m != nil {
				hh := func(s string) string {
					if s == "" {
						return "00"
					}
					return s
				}
				text := tags.ReplaceAllString(strings.Join(lines[i+1:], "\n"), "")
				out = append(out, cue{hh(m[1]) + ":" + m[2] + ":" + m[3] + "." + m[4], hh(m[5]) + ":" + m[6] + ":" + m[7] + "." + m[8], text})
				break
			}
		}
	}
	return out
}

// open opens a test file as the reader takes it.
func open(t *testing.T, path string) (*os.File, int64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	st, _ := f.Stat()
	return f, st.Size()
}

// A Matroska file ffmpeg makes, with an SRT and an ASS track: the reader
// gives the cues ffmpeg does, and ASS's placement besides.
func TestReaderOnFFmpegFiles(t *testing.T) {
	ffmpeg := ffmpegOrSkip(t)
	dir := t.TempDir()
	srt, ass := filepath.Join(dir, "a.srt"), filepath.Join(dir, "b.ass")
	os.WriteFile(srt, []byte(srtText), 0o600)
	os.WriteFile(ass, []byte(assText), 0o600)
	mkv, mp4 := filepath.Join(dir, "v.mkv"), filepath.Join(dir, "v.mp4")
	makeFile(t, ffmpeg, "-f", "lavfi", "-i", "color=c=black:s=64x64:r=10:d=20", "-i", srt, "-i", ass,
		"-map", "0", "-map", "1", "-map", "2", "-c:v", "mpeg4", "-g", "10", "-c:s:0", "srt", "-c:s:1", "ass", mkv)
	makeFile(t, ffmpeg, "-f", "lavfi", "-i", "color=c=black:s=64x64:r=10:d=20", "-i", srt,
		"-map", "0", "-map", "1", "-c:v", "mpeg4", "-c:s", "mov_text", mp4)
	r := Reader{FFmpeg: ffmpeg}
	ctx := context.Background()

	f, size := open(t, mkv)
	for _, c := range []struct {
		index    int
		from, to float64
		want     []cue
	}{
		{1, 0, 10, []cue{{"00:00:01.000", "00:00:02.500", "First line"}, {"00:00:05.000", "00:00:06.000", "Second"}}},
		{1, 4, 20, []cue{{"00:00:05.000", "00:00:06.000", "Second"}, {"00:00:12.200", "00:00:14.000", "Third, much later"}}},
		{2, 0, 20, []cue{{"00:00:03.000", "00:00:04.000", "Top sign"}, {"00:00:07.000", "00:00:08.500", "Leaning\nplain"}}},
	} {
		// The reader's, and ffmpeg's for the same.
		codec, blocks, err := readMatroska(ctx, f, size, c.index, c.from, c.to, noLimit)
		if err != nil {
			t.Fatalf("track %d: %v", c.index, err)
		}
		mine := webVTT(codec, blocks)
		theirs, err := runFFmpeg(ctx, ffmpeg, ffmpegArguments(false, c.index, c.from, c.to, false, true, ""), f, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if got := cuesOf(t, mine); !slices.Equal(got, c.want) {
			t.Errorf("track %d, reader: %q", c.index, got)
		}
		// ffmpeg may give a cue past the end too (it stops loosely).
		got := cuesOf(t, theirs)
		for _, w := range c.want {
			if !slices.Contains(got, w) {
				t.Errorf("track %d, ffmpeg: %q", c.index, got)
			}
		}
		// And through Stretch (the reader first).
		out, err := r.Stretch(ctx, f, size, Track{Index: c.index}, c.from, c.to, 1<<20)
		if err != nil || string(out) != string(mine) {
			t.Errorf("track %d, Stretch: %q %v", c.index, out, err)
		}
	}
	// ASS's placement, which ffmpeg's WebVTT drops.
	if out, _ := r.Stretch(ctx, f, size, Track{Index: 2}, 0, 20, 1<<20); !strings.Contains(string(out), "00:00:03.000 --> 00:00:04.000 line:0\nTop sign") {
		t.Errorf("no placement: %q", out)
	}

	// MP4's mov_text: ffmpeg, from the file's start.
	f, size = open(t, mp4)
	out, err := r.Stretch(ctx, f, size, Track{Index: 1}, 4, 20, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := cuesOf(t, out); !slices.Equal(got, []cue{{"00:00:05.000", "00:00:06.000", "Second"}, {"00:00:12.200", "00:00:14.000", "Third, much later"}}) {
		t.Errorf("mp4: %q", got)
	}

	// A subtitle file beside the video, in Windows-1252: read as such.
	latin := filepath.Join(dir, "fr.srt")
	os.WriteFile(latin, []byte("1\n00:00:01,000 --> 00:00:02,000\nD\xe9j\xe0 vu\n"), 0o600)
	f, size = open(t, latin)
	out, err = r.Stretch(ctx, f, size, Track{External: true}, 0, 10, 1<<20)
	if err != nil || !strings.Contains(string(out), "Déjà vu") {
		t.Errorf("sidecar: %q %v", out, err)
	}
	if textCharset(strings.NewReader("Déjà vu")) != "" || textCharset(strings.NewReader("D\xe9j\xe0")) != "CP1252" {
		t.Error("textCharset")
	}
	// Bytes that aren't Windows-1252's (Windows-1250's ť): a set where
	// every byte is a character, so ffmpeg drops no line.
	if got := textCharset(strings.NewReader("D\xe9j\xe0 \x9d")); got != "ISO-8859-1" {
		t.Errorf("textCharset, not Windows-1252: %q", got)
	}

	// Limits: too large, not a stretch.
	f, size = open(t, mkv)
	if _, err := r.Stretch(ctx, f, size, Track{Index: 1}, 0, 20, 10); err == nil {
		t.Error("over its limit")
	}
	if _, err := r.Stretch(ctx, f, size, Track{Index: 1}, 5, 5, 1<<20); err != ErrInvalid {
		t.Error("an empty stretch:", err)
	}
}
