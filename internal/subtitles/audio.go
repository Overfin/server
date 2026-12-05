package subtitles

import (
	"context"
	"io"
	"math"
)

// AudioFrom says whether the Matroska file's audio track at place (its
// place among the file's tracks, which is ffprobe's stream index) has a
// block starting at or after from seconds: from the cluster the file's
// index (Cues) lists at or before from, to the first such block, else to
// the file's end. Block data is never read, only their headers.
//
// A file's audio can end before its picture (silent end credits): a run
// of ffmpeg started there gets no audio, and an MP4 muxer copying it
// can't write its header (AC-3 and E-AC-3 take theirs from a packet).
//
// It fails for anything it doesn't read (not Matroska, damaged, no index,
// not an audio track), and with ctx's error once ctx ends.
func AudioFrom(ctx context.Context, file io.ReaderAt, size int64, place int, from float64) (bool, error) {
	if !isMatroska(file) {
		return false, errNotRead
	}
	m := &mkv{r: &fileReader{ra: file, size: size}, ctx: ctx, audio: true}
	_, _, err := m.walk(place, from, math.Inf(1))
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, errNotRead
	}
	return m.found, nil
}
