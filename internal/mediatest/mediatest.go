// Package mediatest makes video files for tests, with the ffmpeg on the
// PATH.
package mediatest

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// CoverFirst makes an MP4 of seconds of test picture, 320x180 at 10
// frames a second, a key frame each second, with a cover picture that
// ffmpeg lists first: its moov keeps the cover (udta) before the track,
// as some taggers write it. Its path; the test is skipped without
// ffmpeg.
func CoverFirst(t testing.TB, dir string, seconds int) string {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(ff, append([]string{"-nostdin", "-loglevel", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %v: %v %s", args, err, out)
		}
	}
	main, cover, covered := filepath.Join(dir, "main.mp4"), filepath.Join(dir, "cover.png"), filepath.Join(dir, "covered.mp4")
	run("-f", "lavfi", "-i", "testsrc=s=320x180:r=10:d="+strconv.Itoa(seconds), "-c:v", "mpeg4", "-g", "10", main)
	run("-f", "lavfi", "-i", "color=red:s=200x200:d=1", "-frames:v", "1", cover)
	run("-i", cover, "-i", main, "-map", "0", "-map", "1", "-c", "copy", "-c:v:0", "png", "-disposition:v:0", "attached_pic", covered)
	b, err := os.ReadFile(covered)
	if err != nil {
		t.Fatal(err)
	}
	// moov's children, mvhd first, then udta, then the rest: the same
	// sizes, so every offset still holds.
	for i := 0; i+8 <= len(b); {
		size := int(binary.BigEndian.Uint32(b[i:]))
		if size < 8 || i+size > len(b) {
			t.Fatal("covered.mp4: a box past the end")
		}
		if string(b[i+4:i+8]) == "moov" {
			var head, udta, rest []byte
			for j := i + 8; j < i+size; {
				n := int(binary.BigEndian.Uint32(b[j:]))
				if n < 8 || j+n > i+size {
					t.Fatal("covered.mp4: a box past moov's end")
				}
				switch string(b[j+4 : j+8]) {
				case "mvhd":
					head = append(head, b[j:j+n]...)
				case "udta":
					udta = append(udta, b[j:j+n]...)
				default:
					rest = append(rest, b[j:j+n]...)
				}
				j += n
			}
			if udta == nil {
				t.Fatal("covered.mp4: no udta")
			}
			copy(b[i+8:i+size], bytes.Join([][]byte{head, udta, rest}, nil))
		}
		i += size
	}
	path := filepath.Join(dir, "cover-first.mp4")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
