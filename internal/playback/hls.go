package playback

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/msfp-io/msfp-go/wire"
)

// A delivery's media playlist, made by a Maker, is parsed, never searched
// and replaced (SECURITY.md rule 14). Each URI in it is replaced by a
// neutral name, and the real one stays on the server. Tags outside MSFP's media subset
// are dropped (alternate renditions, subtitles, keys, I-frame playlists).

// ErrBadPlaylist: a playlist Overfin can't vouch for.
var ErrBadPlaylist = errors.New("playback: unexpected playlist content")

// segmentURI is a segment as the Maker names it in its playlist (<n> and
// its extension, the initialization segment -1.mp4): nothing else, no
// path, no query.
var segmentURI = regexp.MustCompile(`^(-?[0-9]{1,6})\.(mp4|m4s|ts|aac|mp3)$`)

var mapURI = regexp.MustCompile(`^#EXT-X-MAP:URI="([^"]*)"$`)

// Rewritten is a playlist safe to send, and the Maker's segment behind
// each neutral name in it.
type Rewritten struct {
	Body  []byte
	Files map[string]string
}

// RewriteVariant rewrites a variant playlist. Segments become seg0.mp4,
// seg1.mp4... and the initialization segment init.mp4. Overfin only
// renames here: what is sent is then checked as MSFP checks a paired
// server's media playlist (wire.FilterPlaylist), the one check of
// playlists, for this server's players as for its peers.
func RewriteVariant(body []byte) (*Rewritten, error) {
	if len(body) > wire.MaxPlaylist {
		return nil, ErrBadPlaylist
	}
	out := Rewritten{Files: map[string]string{}}
	var b bytes.Buffer
	// resolve gives a segment of the playlist its neutral name, and
	// records the Maker's under it.
	resolve := func(uri string) (string, error) {
		m := segmentURI.FindStringSubmatch(uri)
		if m == nil {
			return "", ErrBadPlaylist
		}
		neutral := "seg" + m[1] + "." + m[2]
		if m[1] == "-1" {
			neutral = "init." + m[2]
		}
		out.Files[neutral] = uri
		return neutral, nil
	}

	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#"):
			tag, _, _ := strings.Cut(line, ":")
			if !slices.Contains(wire.MediaSubset, tag) {
				continue // comments and tags outside the subset are dropped
			}
			switch tag {
			case "#EXT-X-MAP":
				mm := mapURI.FindStringSubmatch(line)
				if mm == nil {
					return nil, ErrBadPlaylist
				}
				neutral, err := resolve(mm[1])
				if err != nil {
					return nil, err
				}
				line = `#EXT-X-MAP:URI="` + neutral + `"`
			case "#EXTINF":
				// The duration only (checked below): a segment's title is
				// free text.
				d, _, _ := strings.Cut(line, ",")
				line = d + ","
			}
			b.WriteString(line + "\n")
		default:
			neutral, err := resolve(line)
			if err != nil {
				return nil, err
			}
			b.WriteString(neutral + "\n")
		}
	}
	checked, err := wire.FilterPlaylist(b.Bytes(), wire.MediaSubset, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPlaylist, err)
	}
	out.Body = checked
	return &out, nil
}

// SamePlaylist says whether two media playlists as served (rewritten:
// neutral names) have the same segments: as many, of the same lengths,
// under the same names, after the same initialization segment. A player
// continuing a stream with what it has buffered (Tickets.Continue) then
// finds the next segment where it was.
func SamePlaylist(a, b []byte) bool {
	x, y := segmentsOf(a), segmentsOf(b)
	return len(x) > 0 && slices.Equal(x, y)
}

// segmentsOf lists a playlist's initialization segment, and each segment's
// length and name, in order.
func segmentsOf(body []byte) []string {
	var out []string
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case line == "":
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			out = append(out, line)
		case strings.HasPrefix(line, "#EXTINF:"):
			length, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			out = append(out, "#EXTINF:"+length)
		case !strings.HasPrefix(line, "#"):
			out = append(out, line)
		}
	}
	return out
}
