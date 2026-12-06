package previews

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"github.com/C0PT3R/reelmark"
)

// darkFile is where a set keeps its key frames' darkness: one line each,
// "<ms> <percent>", in time order.
const darkFile = "dark.txt"

var (
	rePTS    = regexp.MustCompile(`pts_time:(-?[0-9.]+)`)
	rePBlack = regexp.MustCompile(`^lavfi\.blackframe\.pblack=(\d+)`)
)

// parseDark reads ffmpeg's metadata print of the key frames' darkness: a
// frame's line with its time, then its pblack line. Key frames can come
// out of order: they are sorted by time.
func parseDark(out []byte) []reelmark.Frame {
	var frames []reelmark.Frame
	at := int64(-1)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if m := rePTS.FindStringSubmatch(line); m != nil {
			s, err := strconv.ParseFloat(m[1], 64)
			at = -1
			if err == nil && s >= 0 {
				at = int64(s*1000 + 0.5)
			}
		} else if m := rePBlack.FindStringSubmatch(line); m != nil && at >= 0 {
			d, _ := strconv.Atoi(m[1])
			frames = append(frames, reelmark.Frame{AtMs: at, Dark: d})
			at = -1
		}
	}
	slices.SortStableFunc(frames, func(a, b reelmark.Frame) int { return int(a.AtMs - b.AtMs) })
	return frames
}

// writeDark keeps the key frames' darkness in a set being made.
func writeDark(made string, frames []reelmark.Frame) error {
	var b bytes.Buffer
	for _, f := range frames {
		fmt.Fprintf(&b, "%d %d\n", f.AtMs, f.Dark)
	}
	return os.WriteFile(filepath.Join(made, darkFile), b.Bytes(), 0o600)
}

// Dark is the darkness of a fingerprint's key frames, measured when its
// previews were made, for reelmark (Analyser.Dark); nil when its set has
// none (made before they were measured).
func (s *Store) Dark(fp string) []reelmark.Frame {
	dir, err := s.folder(fp)
	if err != nil {
		return nil
	}
	if _, ok := s.Get(fp); !ok {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, darkFile))
	if err != nil {
		return nil
	}
	var frames []reelmark.Frame
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		var f reelmark.Frame
		if _, err := fmt.Sscanf(sc.Text(), "%d %d", &f.AtMs, &f.Dark); err != nil {
			return nil
		}
		frames = append(frames, f)
	}
	return frames
}
