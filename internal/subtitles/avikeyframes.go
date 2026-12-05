package subtitles

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
)

// An AVI file's keyframes are in its index (idx1, after its media): the
// entries of its first video stream flagged as keyframes, each the
// stream's next frame, timed by the stream's header (strh: scale, rate,
// start). Those are the frames' decode times, as ffmpeg's avi demuxer
// gives them; the times it makes up to show them (-fflags +genpts) come a
// frame or two later. Reading them costs the file's header and its index
// (16 bytes a frame and audio chunk: about 1 MB for an episode), never
// its media. A file of more than 1 GB (OpenDML, its index in indx chunks)
// has none read here.

const (
	// maxAVIHeader is the largest hdrl read.
	maxAVIHeader = 1 << 20
	// maxIdx1 is the largest index read: a 3-hour film at 60 fps with
	// two audio streams takes about 30 MB.
	maxIdx1 = 64 << 20
	// aviKeyframe is an index entry's keyframe flag (AVIIF_KEYFRAME).
	aviKeyframe = 0x10
)

// isAVI says whether the file is a RIFF AVI.
func isAVI(r io.ReaderAt) bool {
	var b [12]byte
	if _, err := r.ReadAt(b[:], 0); err != nil {
		return false
	}
	return string(b[:4]) == "RIFF" && string(b[8:12]) == "AVI "
}

// aviKeyframes reads the keyframes of an AVI file, in milliseconds from
// its start, sorted.
func aviKeyframes(r io.ReaderAt, size int64) ([]int64, error) {
	var hdrl, idx1 []byte
	var head [12]byte
	// The chunks of the first RIFF: hdrl, movi, idx1.
	for pos := int64(12); pos+8 <= size && (hdrl == nil || idx1 == nil); {
		if _, err := r.ReadAt(head[:], pos); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		n := int64(binary.LittleEndian.Uint32(head[4:8]))
		if n > size-pos-8 {
			return nil, errNotRead
		}
		var err error
		switch id := string(head[:4]); {
		case id == "LIST" && string(head[8:12]) == "hdrl":
			hdrl, err = readChunk(r, pos+12, n-4, maxAVIHeader)
		case id == "idx1":
			idx1, err = readChunk(r, pos+8, n, maxIdx1)
		}
		if err != nil {
			return nil, err
		}
		pos += 8 + n + n&1
	}
	if hdrl == nil || idx1 == nil {
		return nil, errNotRead
	}
	stream, scale, rate, start, err := aviVideo(hdrl)
	if err != nil {
		return nil, err
	}
	// Its chunks are "NNdc" (compressed) or "NNdb" (uncompressed), NN the
	// stream's number.
	ids := [2]string{fmt.Sprintf("%02ddc", stream), fmt.Sprintf("%02ddb", stream)}
	var out []int64
	frame := uint64(start)
	for e := idx1; len(e) >= 16; e = e[16:] {
		id := string(e[:4])
		if id != ids[0] && id != ids[1] {
			continue
		}
		if binary.LittleEndian.Uint32(e[4:8])&aviKeyframe != 0 {
			if len(out) >= maxKeyframes {
				return nil, errNotRead
			}
			out = append(out, int64(frame*uint64(scale)*1000/uint64(rate)))
		}
		frame++
	}
	if len(out) < 2 {
		// None, or every frame its own (no index flags): nothing to cut at.
		return nil, errNotRead
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// readChunk reads n bytes at pos, at most limit.
func readChunk(r io.ReaderAt, pos, n, limit int64) ([]byte, error) {
	if n < 0 || n > limit {
		return nil, errNotRead
	}
	b := make([]byte, n)
	if _, err := r.ReadAt(b, pos); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b, nil
}

// aviVideo finds, in hdrl, the first video stream: its number (its place
// among the strl lists) and its header's timing.
func aviVideo(hdrl []byte) (stream int, scale, rate, start uint32, err error) {
	stream = -1
	for b := hdrl; len(b) >= 8; {
		n := uint64(binary.LittleEndian.Uint32(b[4:8]))
		if n > uint64(len(b)-8) {
			return 0, 0, 0, 0, errNotRead
		}
		body := b[8 : 8+n]
		if string(b[:4]) == "LIST" && len(body) >= 4 && string(body[:4]) == "strl" {
			stream++
			// strh comes first in a strl: fccType, fccHandler, flags,
			// priority and language, initial frames, scale, rate, start.
			if s := body[4:]; len(s) >= 8+36 && string(s[:4]) == "strh" && string(s[8:12]) == "vids" {
				h := s[8:]
				scale = binary.LittleEndian.Uint32(h[20:24])
				rate = binary.LittleEndian.Uint32(h[24:28])
				start = binary.LittleEndian.Uint32(h[28:32])
				if scale == 0 || rate == 0 {
					return 0, 0, 0, 0, errNotRead
				}
				return stream, scale, rate, start, nil
			}
		}
		step := 8 + n + n&1
		if step > uint64(len(b)) {
			break
		}
		b = b[step:]
	}
	return 0, 0, 0, 0, errNotRead
}
