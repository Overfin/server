package playback

import (
	"errors"
	"strings"
	"testing"
)

const variant = `#EXTM3U
#EXT-X-PLAYLIST-TYPE:VOD
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-MAP:URI="-1.mp4"
#EXTINF:6.0, nodesc
0.mp4
#EXTINF:6.0, nodesc
1.mp4
#EXT-X-KEY:METHOD=AES-128,URI="https://198.51.100.1/key"
#EXT-X-ENDLIST
`

// The Maker's segments get neutral names, each kept with the segment
// behind it; tags outside the subset go.
func TestRewriteVariant(t *testing.T) {
	r, err := RewriteVariant([]byte(variant))
	if err != nil {
		t.Fatal(err)
	}
	out := string(r.Body)
	for _, leak := range []string{"198.51.100.1", "EXT-X-KEY", "nodesc"} {
		if strings.Contains(out, leak) {
			t.Errorf("output contains %q:\n%s", leak, out)
		}
	}
	for _, want := range []string{`#EXT-X-MAP:URI="init.mp4"`, "\nseg0.mp4\n", "\nseg1.mp4\n", "#EXT-X-ENDLIST"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if r.Files["seg1.mp4"] != "1.mp4" || r.Files["init.mp4"] != "-1.mp4" {
		t.Errorf("segments: %v", r.Files)
	}
}

// Anything but a segment's own name refuses the playlist.
func TestRewriteRefuses(t *testing.T) {
	bad := map[string]string{
		"absolute segment":  "#EXTM3U\nhttp://198.51.100.1/0.mp4\n",
		"protocol relative": "#EXTM3U\n//198.51.100.1/0.mp4\n",
		"traversal":         "#EXTM3U\n../0.mp4\n",
		"unknown segment":   "#EXTM3U\n0.exe\n",
		"rooted path":       "#EXTM3U\n/0.mp4\n",
		"a folder":          "#EXTM3U\nmain/0.mp4\n",
		"a query":           "#EXTM3U\n0.mp4?key=SECRET\n",
		"map elsewhere":     "#EXTM3U\n#EXT-X-MAP:URI=\"http://198.51.100.1/x.mp4\"\n",
		"not a playlist":    "<html>hello</html>",
	}
	for name, body := range bad {
		if _, err := RewriteVariant([]byte(body)); !errors.Is(err, ErrBadPlaylist) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// What Overfin sends stays within MSFP's HLS subset, which a paired
// server checks: a segment's title is dropped, its duration kept, and a
// tag with a uri= that isn't a file of the stream refuses the playlist, as
// MSFP refuses it (media, section 3.1).
func TestRewriteKeepsToTheSubset(t *testing.T) {
	r, err := RewriteVariant([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-PLAYLIST-TYPE:VOD\n" +
		"#EXTINF:6.0, uri=\"a/b\"\n0.ts\n#EXT-X-ENDLIST\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXTINF:6.0,\nseg0.ts\n#EXT-X-ENDLIST\n"; string(r.Body) != want {
		t.Fatalf("%q", r.Body)
	}
	if _, err := RewriteVariant([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-PLAYLIST-TYPE:VOD uri=\"a/b\"\n" +
		"#EXTINF:6.0,\n0.ts\n#EXT-X-ENDLIST\n")); !errors.Is(err, ErrBadPlaylist) {
		t.Fatalf("a stray uri=: %v", err)
	}
}
