package subtitles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
)

// The keyframe reader shares the Matroska reader's parts (readLayout,
// the element reading and its limits); both may move to a package of
// their own.

const (
	videoTrackType = 1
	cueTrackID     = 0xF7
	// maxKeyframes is the most cue points kept: a keyframe a second for
	// more than a day of video.
	maxKeyframes = 100_000
)

// ErrNoKeyframes is a file whose keyframes aren't read here: not
// Matroska, MP4 nor AVI, damaged or hostile, without an index (a
// fragmented MP4, an AVI over 1 GB), or without a video track in it.
var ErrNoKeyframes = errors.New("subtitles: no keyframes from the file's index")

// Keyframes are a Matroska, MP4 or AVI file's video keyframes, in
// milliseconds from its start, sorted. In Matroska, the cue points its
// index (Cues) lists for its first video track; in MP4, its first video
// track's sync samples (mp4Keyframes); in AVI, its index's keyframes
// (aviKeyframes). Muxers list every keyframe there (checked against ffprobe
// on real files, 2026-12-02: HDTV, Blu-ray, web, 4K, each the
// same). Reading them costs the file's header and its index, about
// 150 KB, never its clusters.
//
// A read the file itself fails (an I/O error, a share gone for a moment)
// is that error, never ErrNoKeyframes: the file may have them.
func Keyframes(ctx context.Context, file io.ReaderAt, size int64) ([]int64, error) {
	var magic [4]byte
	if _, err := file.ReadAt(magic[:], 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("subtitles: reading a file's keyframes: %w", err)
	}
	var times []int64
	var err error
	switch {
	case isMatroska(file):
		r := &fileReader{ra: file, size: size}
		times, err = keyframes(r)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if r.failed != nil {
			return nil, fmt.Errorf("subtitles: reading a file's keyframes: %w", r.failed)
		}
	case isMP4(file) || isAVI(file):
		if isAVI(file) {
			times, err = aviKeyframes(ctx, file, size)
		} else {
			times, err = mp4Keyframes(ctx, file, size)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil && !errors.Is(err, errNotRead) {
			return nil, fmt.Errorf("subtitles: reading a file's keyframes: %w", err)
		}
	default:
		return nil, ErrNoKeyframes
	}
	if err != nil || len(times) == 0 {
		return nil, ErrNoKeyframes
	}
	return times, nil
}

func keyframes(r *fileReader) ([]int64, error) {
	l, err := readLayout(r)
	if err != nil {
		return nil, err
	}
	// The first video track's number.
	tracks, err := r.elementAt(l.tracksAt, tracksID, maxHeader)
	if err != nil {
		return nil, err
	}
	var video uint64
	if err := eachChild(tracks, func(id uint32, entry []byte) error {
		if id != trackEntryID || video != 0 {
			return nil
		}
		var number, kind uint64
		if err := eachChild(entry, func(id uint32, data []byte) error {
			var err error
			switch id {
			case trackNumberID:
				number, err = uintOf(data)
			case trackTypeID:
				kind, err = uintOf(data)
			}
			return err
		}); err != nil {
			return err
		}
		if kind == videoTrackType && number != 0 {
			video = number
		}
		return nil
	}); err != nil || video == 0 {
		return nil, errNotRead
	}
	cues, err := r.elementAt(l.cuesAt, cuesID, maxCues)
	if err != nil {
		return nil, err
	}
	var out []int64
	if err := eachChild(cues, func(id uint32, point []byte) error {
		if id != cuePointID {
			return nil
		}
		var tick uint64
		hasTime, ours := false, false
		if err := eachChild(point, func(id uint32, data []byte) error {
			switch id {
			case cueTimeID:
				v, err := uintOf(data)
				tick, hasTime = v, true
				return err
			case cueTrackPositionsID:
				return eachChild(data, func(id uint32, data []byte) error {
					if id == cueTrackID {
						v, err := uintOf(data)
						if v == video {
							ours = true
						}
						return err
					}
					return nil
				})
			}
			return nil
		}); err != nil {
			return err
		}
		if !hasTime || !ours {
			return nil
		}
		if len(out) >= maxKeyframes || tick > maxPosition/l.scale {
			return errNotRead
		}
		out = append(out, int64(tick*l.scale/1_000_000))
		return nil
	}); err != nil {
		return nil, err
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
