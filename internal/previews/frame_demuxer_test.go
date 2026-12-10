package previews

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Frame forces the file's sniffed demuxer, as Make and marks do: a
// "video" that is really an HLS playlist isn't run as one. With a fake
// ffmpeg that records its arguments, no real ffmpeg needed.
func TestFrameForcesTheDemuxer(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\nprintf 'JPEG'\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(dir, "episode.mkv")
	if err := os.WriteFile(video, []byte("#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXTINF:10,\n/elsewhere/secret.ts\n#EXT-X-ENDLIST\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(video)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, ferr := Frame(context.Background(), fake, f, 1, false)
	b, _ := os.ReadFile(argsFile)
	args := strings.Split(strings.TrimSpace(string(b)), "\n")
	ran := len(b) > 0
	forced := false
	for i, a := range args {
		if a == "-f" && i+1 < len(args) && args[i+1] != "mjpeg" {
			forced = true
		}
	}
	if ran && !forced {
		t.Fatalf("ffmpeg ran on a playlist with no demuxer forced (Frame err %v); args: %q", ferr, args)
	}
}

// The same with the real ffmpeg: a library "episode" that is a DASH
// manifest doesn't make Frame return a picture of a video outside the
// libraries (rule 78). ffmpeg 7.1 refuses HLS under a non-standard name,
// but not DASH.
func TestFrameReadsNothingOutside(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	outside := filepath.Join(t.TempDir(), "private.mp4")
	if out, err := exec.Command(ff, "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:r=10:d=4",
		"-c:v", "mpeg4", outside).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	video := filepath.Join(t.TempDir(), "episode.mkv")
	mpd := `<?xml version="1.0"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT4S" minBufferTime="PT1S" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011">
 <Period><AdaptationSet mimeType="video/mp4"><Representation id="1" bandwidth="100000" width="320" height="240" codecs="mp4v">
  <BaseURL>file:` + outside + `</BaseURL>
 </Representation></AdaptationSet></Period>
</MPD>
`
	if err := os.WriteFile(video, []byte(mpd), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(video)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := Frame(context.Background(), ff, f, 1, false)
	if err == nil && len(b) > 0 {
		t.Fatalf("Frame of a DASH manifest in a library returned a %d-byte JPEG of %s, a file outside it", len(b), outside)
	}
	t.Logf("refused: %v", err)
}
