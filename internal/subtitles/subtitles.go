// Package subtitles reads stretches of subtitle tracks from the libraries'
// files, for MSFP's subtitle parts (MSFP Media, section 3.4): text as
// WebVTT, pictures (PGS) as a .sup stream, as they are; the caller checks
// both (wire.RebuildWebVTT, wire.CheckPGS) before anything leaves.
//
// A track inside a Matroska file is read from the file's own index, which
// stops at the stretch's end whatever the track holds; anything else (MP4,
// TS, a subtitle file beside the video), and any Matroska file the reader
// gives up on, is read by ffmpeg. The files are untrusted: the reader
// checks every size against fixed limits, ffmpeg reads only the file
// Overfin opened, and both run within a time and a size limit.
package subtitles

import (
	"context"
	"errors"
	"math"
	"os"
	"time"

	"github.com/msfp-io/msfp-go/describe"
)

// MaxLength is the longest stretch one read may cover, in seconds.
const MaxLength = 600

// TimeLimit is how long one stretch may take to read.
var TimeLimit = 30 * time.Second

// ErrInvalid is a stretch that isn't one: from and to aren't numbers,
// from is before 0, to isn't after it, or they're over MaxLength apart.
var ErrInvalid = errors.New("subtitles: not a stretch")

// Track is the track a stretch is read of.
type Track struct {
	// External: a subtitle file of its own (beside the video); else Index
	// is the video file's stream (ffprobe's index).
	External bool
	Index    int
	// Pictures: PGS, read as a .sup stream; else text, as WebVTT.
	Pictures bool
	// Format: an external file's, as probed (subrip, webvtt, ass, ssa,
	// hdmv_pgs_subtitle); ffmpeg reads it as that, never as what it guesses.
	Format string
}

// fileDemuxers are ffmpeg's demuxers for the subtitle files read, by their
// probed format.
var fileDemuxers = map[string]string{"subrip": "srt", "webvtt": "webvtt", "ass": "ass", "ssa": "ass", "hdmv_pgs_subtitle": "sup"}

// Reader reads stretches with the Matroska reader, and ffmpeg.
type Reader struct {
	// FFmpeg is ffmpeg's path.
	FFmpeg string
}

// Stretch reads track's subtitles that start in [from, to) seconds of the
// file's time from file (open, of size bytes), at most max bytes of them.
// Errors: ErrInvalid, ErrTooSlow, ErrTooLarge, ErrFailed, or ctx's.
func (r Reader) Stretch(ctx context.Context, file *os.File, size int64, t Track, from, to float64, max int) ([]byte, error) {
	if math.IsNaN(from) || math.IsInf(from, 0) || math.IsNaN(to) || math.IsInf(to, 0) || from < 0 || to <= from || to-from > MaxLength {
		return nil, ErrInvalid
	}
	limited, cancel := context.WithTimeout(ctx, TimeLimit)
	defer cancel()
	out, err := r.stretch(limited, file, size, t, from, to, max)
	if err != nil && ctx.Err() == nil && limited.Err() != nil {
		return nil, ErrTooSlow
	}
	return out, err
}

func (r Reader) stretch(ctx context.Context, file *os.File, size int64, t Track, from, to float64, max int) ([]byte, error) {
	matroska := !t.External && isMatroska(file)
	if matroska {
		out, err := fromMatroska(ctx, file, size, t, from, to, max)
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	// Read as its type only: a file that's really a playlist (a DASH
	// manifest naming another file) can't make ffmpeg read another (rules
	// 78, 141). A video file as its sniffed type; a subtitle file as its
	// probed format.
	demuxer := ""
	if t.External {
		demuxer = fileDemuxers[t.Format]
	} else {
		head := make([]byte, describe.SniffSize)
		n, _ := file.ReadAt(head, 0)
		demuxer = describe.Demuxer(describe.Sniff(head[:n]))
	}
	if demuxer == "" {
		return nil, ErrFailed
	}
	input := file
	if t.External && !t.Pictures {
		if enc := textEncoding(file); enc != nil {
			text, err := recoded(file, size, enc)
			if err != nil {
				return nil, err
			}
			defer text.Close()
			input = text
		}
	}
	return runFFmpeg(ctx, r.FFmpeg, ffmpegArguments(t.External, t.Index, from, to, t.Pictures, matroska, demuxer), input, max)
}

// fromMatroska reads a stretch with the Matroska reader; errNotRead when
// the file or the track isn't one it reads, or the result isn't what was
// asked. The blocks kept are held to the same limit as the output, while
// they're read: a track of many large blocks gives up early.
func fromMatroska(ctx context.Context, file *os.File, size int64, t Track, from, to float64, max int) ([]byte, error) {
	codec, blocks, err := readMatroska(ctx, file, size, t.Index, from, to, int64(max))
	if err != nil {
		return nil, err
	}
	pictures, known := matroskaCodecs[codec]
	if !known || pictures != t.Pictures {
		return nil, errNotRead
	}
	var out []byte
	if pictures {
		if out, err = sup(blocks); err != nil {
			return nil, err
		}
	} else {
		out = webVTT(codec, blocks)
	}
	if len(out) > max {
		return nil, errNotRead
	}
	return out, nil
}
