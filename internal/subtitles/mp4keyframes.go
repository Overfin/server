package subtitles

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"slices"
)

// An MP4 file's keyframes are in its header (moov): the sync samples
// (stss) of its first video track, timed by its sample tables (stts, the
// decode times; ctts, the shown times) and its edit list (elst), as
// ffmpeg's mov demuxer times them. Reading them costs the file's top-level
// box headers and its moov, about 2 MB for an episode, never its media.

// maxMoov is the largest moov read: the tables of a long film with a
// keyframe a second take far less.
const maxMoov = 64 << 20

// isMP4 says whether the file starts with an MP4 or QuickTime box.
func isMP4(r io.ReaderAt) bool {
	var b [8]byte
	if _, err := r.ReadAt(b[:], 0); err != nil {
		return false
	}
	switch string(b[4:]) {
	case "ftyp", "moov", "free", "skip", "wide", "mdat":
		return true
	}
	return false
}

// mp4Keyframes reads the keyframes of an MP4 file, in milliseconds from its
// start, sorted. A fragmented file (its samples in moof boxes, none in its
// moov) has none here.
func mp4Keyframes(ctx context.Context, r io.ReaderAt, size int64) ([]int64, error) {
	moov, err := mp4Moov(ctx, r, size)
	if err != nil {
		return nil, err
	}
	var movieScale uint32
	var out []int64
	err = eachBox(moov, func(kind string, body []byte) error {
		switch kind {
		case "mvhd":
			movieScale = mvhdScale(body)
		case "mvex":
			return errNotRead
		case "trak":
			if out != nil {
				return nil
			}
			times, err := trakKeyframes(body, movieScale)
			if err != nil {
				return err
			}
			out = times
		}
		return nil
	})
	if err != nil || len(out) == 0 {
		return nil, errNotRead
	}
	return out, nil
}

// mp4Moov reads the file's moov, wherever it is among its top-level boxes.
// ctx ends it: a file of millions of tiny boxes is as many reads.
func mp4Moov(ctx context.Context, r io.ReaderAt, size int64) ([]byte, error) {
	var head [16]byte
	for pos, i := int64(0), 0; pos+8 <= size; i++ {
		if i%1024 == 1023 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if _, err := r.ReadAt(head[:8], pos); err != nil {
			return nil, err
		}
		n, hdr := int64(binary.BigEndian.Uint32(head[:4])), int64(8)
		kind := string(head[4:8])
		switch n {
		case 0:
			n = size - pos
		case 1:
			// A large size whose header the file ends inside: a file cut
			// short (a copy interrupted), not one unreadable for now.
			if pos+16 > size {
				return nil, errNotRead
			}
			if _, err := r.ReadAt(head[8:16], pos+8); err != nil {
				return nil, err
			}
			n, hdr = int64(binary.BigEndian.Uint64(head[8:16])), 16
		}
		if n < hdr || n > size-pos {
			return nil, errNotRead
		}
		switch kind {
		case "moof":
			return nil, errNotRead
		case "moov":
			if n-hdr > maxMoov {
				return nil, errNotRead
			}
			moov := make([]byte, n-hdr)
			if _, err := r.ReadAt(moov, pos+hdr); err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			return moov, nil
		}
		pos += n
	}
	return nil, errNotRead
}

// eachBox calls fn with each box in b, its type and its body.
func eachBox(b []byte, fn func(kind string, body []byte) error) error {
	for len(b) >= 8 {
		n, hdr := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		kind := string(b[4:8])
		switch n {
		case 0:
			n = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return errNotRead
			}
			n, hdr = binary.BigEndian.Uint64(b[8:16]), 16
		}
		if n < hdr || n > uint64(len(b)) {
			return errNotRead
		}
		if err := fn(kind, b[hdr:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// child is the body of the box of that path under b; nil when there's none.
func child(b []byte, path ...string) []byte {
	for _, want := range path {
		var found []byte
		_ = eachBox(b, func(kind string, body []byte) error {
			if kind == want && found == nil {
				found = body
			}
			return nil
		})
		if found == nil {
			return nil
		}
		b = found
	}
	return b
}

// mvhdScale is the movie's timescale (the edit list's durations are in it).
func mvhdScale(b []byte) uint32 {
	if len(b) < 1 {
		return 0
	}
	if b[0] == 1 {
		if len(b) < 24 {
			return 0
		}
		return binary.BigEndian.Uint32(b[20:24])
	}
	if len(b) < 16 {
		return 0
	}
	return binary.BigEndian.Uint32(b[12:16])
}

// trakKeyframes is the trak's keyframes when it's a video track with
// several samples and a table of its sync samples; nil, no error, for
// another track.
func trakKeyframes(trak []byte, movieScale uint32) ([]int64, error) {
	hdlr := child(trak, "mdia", "hdlr")
	if len(hdlr) < 12 || string(hdlr[8:12]) != "vide" {
		return nil, nil
	}
	mdhd := child(trak, "mdia", "mdhd")
	scale := mvhdScale(mdhd) // mdhd's timescale sits where mvhd's does
	stbl := child(trak, "mdia", "minf", "stbl")
	stts, stss := fullBox(child(stbl, "stts")), fullBox(child(stbl, "stss"))
	if scale == 0 || stts == nil || stss == nil {
		// Without stss every sample is a keyframe (a picture, or an
		// intra-only codec): not a stream to cut at its keyframes.
		return nil, nil
	}
	syncs, err := table(stss, 4)
	if err != nil {
		return nil, err
	}
	if syncs.n < 2 {
		return nil, nil
	}
	if syncs.n > maxKeyframes {
		return nil, errNotRead
	}
	runs, err := table(stts, 8)
	if err != nil {
		return nil, err
	}
	var offsets entries
	if ctts := fullBox(child(stbl, "ctts")); ctts != nil {
		if offsets, err = table(ctts, 8); err != nil {
			return nil, err
		}
	}
	shift, ok := editShift(child(trak, "edts", "elst"), movieScale, scale)
	if !ok {
		return nil, errNotRead
	}

	// Each sync sample's decode time (stts) and shown time (ctts), in
	// sample order: the sync samples come sorted.
	out := make([]int64, 0, syncs.n)
	var sample, dts uint64 = 1, 0
	run, left := 0, uint64(0)
	if runs.n > 0 {
		left = uint64(binary.BigEndian.Uint32(runs.at(0)))
	}
	off, offLeft := 0, uint64(0)
	if offsets.n > 0 {
		offLeft = uint64(binary.BigEndian.Uint32(offsets.at(0)))
	}
	for i := range syncs.n {
		want := uint64(binary.BigEndian.Uint32(syncs.at(i)))
		if want < sample {
			return nil, errNotRead
		}
		// Advance through stts and ctts to sample want.
		for sample < want {
			for left == 0 {
				if run++; run >= runs.n {
					return nil, errNotRead
				}
				left = uint64(binary.BigEndian.Uint32(runs.at(run)))
			}
			step := min(left, want-sample)
			// A crafted file's times past int64's (in ms, they went
			// negative): not read.
			delta := uint64(binary.BigEndian.Uint32(runs.at(run)[4:]))
			if delta > 0 && step > (math.MaxInt64-math.MaxInt32-dts)/delta {
				return nil, errNotRead
			}
			dts += step * delta
			left -= step
			for n := step; n > 0 && offsets.b != nil; {
				for offLeft == 0 {
					if off++; off >= offsets.n {
						return nil, errNotRead
					}
					offLeft = uint64(binary.BigEndian.Uint32(offsets.at(off)))
				}
				d := min(offLeft, n)
				offLeft -= d
				n -= d
			}
			sample += step
		}
		pts := int64(dts)
		if offsets.b != nil {
			for offLeft == 0 {
				if off++; off >= offsets.n {
					return nil, errNotRead
				}
				offLeft = uint64(binary.BigEndian.Uint32(offsets.at(off)))
			}
			// Signed in version 1, and in practice in version 0 too
			// (ffmpeg reads it so).
			pts += int64(int32(binary.BigEndian.Uint32(offsets.at(off)[4:])))
		}
		if shift > 0 && pts > math.MaxInt64-shift {
			return nil, errNotRead
		}
		pts += shift
		if pts < 0 {
			continue
		}
		if pts > math.MaxInt64/1000 {
			return nil, errNotRead // a crafted file: in ms, it went negative
		}
		out = append(out, pts*1000/int64(scale))
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// fullBox is a full box's body past its version and flags; nil for none.
func fullBox(b []byte) []byte {
	if len(b) < 4 {
		return nil
	}
	return b[4:]
}

// entries are a sample table's entries, read where they are: a slice of
// each took several times the table's own size (a crafted moov's, up to
// maxMoov). b is nil for no table.
type entries struct {
	b       []byte
	size, n int
}

// at is entry i.
func (e entries) at(i int) []byte { return e.b[i*e.size : (i+1)*e.size] }

// table is the entries of a sample table (a count, then entries of size
// bytes each).
func table(b []byte, size int) (entries, error) {
	if len(b) < 4 {
		return entries{}, errNotRead
	}
	n := uint64(binary.BigEndian.Uint32(b))
	b = b[4:]
	if n > uint64(len(b)/size) {
		return entries{}, errNotRead
	}
	return entries{b: b[:n*uint64(size)], size: size, n: int(n)}, nil
}

// editShift is what the edit list adds to the track's times, in its
// timescale, as ffmpeg's mov demuxer applies it: empty edits first delay
// the track, then the first edit's media time is where it starts. False
// for a shift past int64's (a crafted file).
func editShift(elst []byte, movieScale, scale uint32) (int64, bool) {
	if len(elst) < 8 || movieScale == 0 {
		return 0, true
	}
	version := elst[0]
	if version > 1 {
		return 0, true
	}
	entries, err := table(elst[4:], map[byte]int{0: 12, 1: 20}[version])
	if err != nil {
		return 0, true
	}
	var shift int64
	for i := range entries.n {
		e := entries.at(i)
		var duration uint64
		var media int64
		if version == 1 {
			duration, media = binary.BigEndian.Uint64(e), int64(binary.BigEndian.Uint64(e[8:]))
		} else {
			duration, media = uint64(binary.BigEndian.Uint32(e)), int64(int32(binary.BigEndian.Uint32(e[4:])))
		}
		if media == -1 {
			// Each delay at most int32's in ms-sized steps: the sum stays far
			// from int64's.
			if duration > math.MaxInt32*uint64(movieScale)/max(uint64(scale), 1) {
				return 0, false
			}
			shift += int64(duration) * int64(scale) / int64(movieScale)
			if shift > math.MaxInt64/2 {
				return 0, false
			}
			continue
		}
		if media < 0 {
			return 0, false
		}
		return shift - media, true
	}
	return shift, true
}
