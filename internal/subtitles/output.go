package subtitles

import (
	"fmt"
	"math"
	"strings"
)

// matroskaCodecs are the Matroska subtitle codecs read, and whether each
// is pictures (PGS, a .sup stream) or text (WebVTT).
var matroskaCodecs = map[string]bool{
	"S_TEXT/UTF8": false, "S_TEXT/ASCII": false, "S_TEXT/WEBVTT": false,
	"S_TEXT/ASS": false, "S_ASS": false, "S_TEXT/SSA": false, "S_SSA": false,
	"S_HDMV/PGS": true,
}

// isASS says whether a Matroska codec is ASS's or SSA's.
func isASS(codec string) bool {
	switch codec {
	case "S_TEXT/ASS", "S_TEXT/SSA", "S_ASS", "S_SSA":
		return true
	}
	return false
}

// webVTT is WebVTT from text blocks: SRT's and WebVTT's text, ASS's and
// SSA's text field, their ASS tags turned into WebVTT's (assToWebVTT). A
// block without a duration lasts until the next, at most five seconds.
func webVTT(codec string, blocks []Block) []byte {
	ass := isASS(codec)
	var vtt strings.Builder
	vtt.WriteString("WEBVTT\n")
	for i, b := range blocks {
		text := strings.ReplaceAll(string(b.Data), "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
		if ass {
			text = assField(text)
		}
		text, settings := assToWebVTT(text, ass)
		// One cue: no blank line inside it, no timing arrow in its text.
		var lines []string
		for _, line := range strings.Split(text, "\n") {
			for strings.Contains(line, "-->") { // "--->" once replaced is "-->" again
				line = strings.ReplaceAll(line, "-->", "->")
			}
			if l := strings.TrimSpace(line); l != "" {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			continue
		}
		// Its duration, or without one (none, or one no line lasts), 5 s,
		// until the next line if it starts sooner.
		end := b.Start + b.Duration
		if !(b.Duration > 0 && b.Duration <= maxCue) {
			end = b.Start + 5
			if i+1 < len(blocks) && blocks[i+1].Start > b.Start {
				end = min(end, blocks[i+1].Start)
			}
		}
		fmt.Fprintf(&vtt, "\n%s --> %s%s\n%s\n", vttTime(b.Start), vttTime(end), settings, strings.Join(lines, "\n"))
	}
	return []byte(vtt.String())
}

// maxCue is the longest a line is shown: a longer duration is a broken
// one (a cue past 999 hours isn't even WebVTT's).
const maxCue = 3600.0

// assField is an ASS or SSA block's text field: its ninth (ReadOrder,
// Layer or Marked, Style, Name, MarginL, MarginR, MarginV, Effect, Text).
func assField(block string) string {
	fields := strings.SplitN(block, ",", 9)
	if len(fields) == 9 {
		return fields[8]
	}
	return block
}

func vttTime(s float64) string {
	ms := int64(math.Round(s * 1000))
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3_600_000, ms/60_000%60, ms/1000%60, ms%1000)
}

// sup is a .sup stream from PGS blocks: each block's segments (type,
// size, data), each with the header a .sup file gives it ("PG", the
// block's time on the 90 kHz clock, no decoding time). A segment that
// overruns its block gives up the stretch (ffmpeg reads it then).
func sup(blocks []Block) ([]byte, error) {
	var out []byte
	for _, b := range blocks {
		pts := uint32(int64(math.Round(b.Start*90000)) & 0xFFFFFFFF)
		d := b.Data
		for at := 0; at+3 <= len(d); {
			size := int(d[at+1])<<8 | int(d[at+2])
			if at+3+size > len(d) {
				return nil, errNotRead
			}
			out = append(out, 'P', 'G', byte(pts>>24), byte(pts>>16), byte(pts>>8), byte(pts), 0, 0, 0, 0)
			out = append(out, d[at:at+3+size]...)
			at += 3 + size
		}
	}
	return out, nil
}
