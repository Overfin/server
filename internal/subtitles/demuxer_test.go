package subtitles

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ffmpeg reads a stretch's file as its type only, never as what it
// guesses: a video file as its sniffed type, a subtitle file as its
// probed format; a file of neither (a playlist, a DASH manifest naming
// another file) isn't read (rules 78, 141). A fake ffmpeg records its
// arguments.
func TestStretchForcesTheDemuxer(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\nprintf 'WEBVTT\\n\\n'\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	r := Reader{FFmpeg: fake}
	ran := func(name, content string, track Track) ([]string, error) {
		t.Helper()
		os.Remove(argsFile)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		_, err = r.Stretch(context.Background(), f, int64(len(content)), track, 0, 10, 1<<20)
		b, rerr := os.ReadFile(argsFile)
		if rerr != nil {
			return nil, err
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n"), err
	}
	forced := func(args []string, demuxer string) bool {
		i := slices.Index(args, "-i")
		return i >= 2 && args[i-2] == "-f" && args[i-1] == demuxer
	}
	mpd := `<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011"><Period><AdaptationSet><Representation>` +
		`<BaseURL>file:/elsewhere/private.mkv</BaseURL></Representation></AdaptationSet></Period></MPD>`
	if args, _ := ran("episode.mkv", mpd, Track{Index: 2}); args != nil {
		t.Errorf("a video that is a DASH manifest read: %q", args)
	}
	if args, _ := ran("episode.fr.srt", mpd, Track{External: true}); args != nil {
		t.Errorf("a subtitle file of no known format read: %q", args)
	}
	if args, _ := ran("episode.fr.srt", mpd, Track{External: true, Format: "subrip"}); !forced(args, "srt") {
		t.Errorf("a subtitle file not read as its probed format: %q", args)
	}
	ts := strings.Repeat("\x47"+strings.Repeat("\x00", 187), 8) // MPEG-TS packets
	if args, _ := ran("episode.ts", ts, Track{Index: 2}); !forced(args, "mpegts") {
		t.Errorf("a video not read as its sniffed type: %q", args)
	}
}
