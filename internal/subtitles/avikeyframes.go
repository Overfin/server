package subtitles

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

// An AVI file's keyframes are in its index (idx1, after its media): the
// entries of its first video stream flagged as keyframes, each the
// stream's next frame, timed by the stream's header (strh: scale, rate,
// start). Those are the frames' decode times, as ffmpeg's avi demuxer
// gives them; the times it makes up to show them (-fflags +genpts) come a
// frame or two later. Reading them costs the file's header and its index
// (16 bytes a frame and audio chunk: about 1 MB for an episode), and for
// H.264 its first picture when the header lacks its SPS. A file of more
// than 1 GB (OpenDML, its index in indx chunks) has none read here, nor an
// H.264 file whose pictures may be shown out of decode order (h264order.go):
// it's transcoded, not remuxed.

const (
	// maxAVIHeader is the largest hdrl read.
	maxAVIHeader = 1 << 20
	// maxIdx1 is the largest index read: a 3-hour film at 60 fps with
	// two audio streams takes about 30 MB.
	maxIdx1 = 64 << 20
	// aviKeyframe is an index entry's keyframe flag (AVIIF_KEYFRAME).
	aviKeyframe = 0x10
	// maxFirstPicture is the most read of an H.264 AVI's first picture,
	// for its SPS, which comes first.
	maxFirstPicture = 64 << 10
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
func aviKeyframes(ctx context.Context, r io.ReaderAt, size int64) ([]int64, error) {
	var hdrl, idx1 []byte
	var head [12]byte
	movi := int64(-1) // where the movi list's own id is
	// More RIFFs after the first (OpenDML's AVIX, past 1 GB): its idx1
	// covers the first's frames alone.
	if _, err := r.ReadAt(head[:8], 0); err != nil {
		return nil, err
	}
	if end := 8 + int64(binary.LittleEndian.Uint32(head[4:8])); end+8 <= size {
		if _, err := r.ReadAt(head[:4], end+end&1); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if string(head[:4]) == "RIFF" {
			return nil, errNotRead
		}
	}
	// The chunks of the first RIFF: hdrl, movi, idx1. ctx ends it: a file
	// of millions of empty chunks is as many reads.
	for pos, i := int64(12), 0; pos+8 <= size && (hdrl == nil || idx1 == nil); i++ {
		if i%1024 == 1023 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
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
		case id == "LIST" && string(head[8:12]) == "movi":
			movi = pos + 8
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
	stream, scale, rate, start, strf, err := aviVideo(hdrl)
	if err != nil {
		return nil, err
	}
	// Its chunks are "NNdc" (compressed) or "NNdb" (uncompressed), NN the
	// stream's number.
	ids := [2]string{fmt.Sprintf("%02ddc", stream), fmt.Sprintf("%02ddb", stream)}
	if aviH264(strf) && aviReorders(r, size, strf, idx1, ids, movi) {
		return nil, errNotRead
	}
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
			if frame > math.MaxInt64/1000/max(uint64(scale), 1) {
				return nil, errNotRead // a crafted file: in ms, it went negative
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
// among the strl lists), its header's timing, and its format (strf).
func aviVideo(hdrl []byte) (stream int, scale, rate, start uint32, strf []byte, err error) {
	stream = -1
	for b := hdrl; len(b) >= 8; {
		n := uint64(binary.LittleEndian.Uint32(b[4:8]))
		if n > uint64(len(b)-8) {
			return 0, 0, 0, 0, nil, errNotRead
		}
		body := b[8 : 8+n]
		if string(b[:4]) == "LIST" && len(body) >= 4 && string(body[:4]) == "strl" {
			stream++
			// strh comes first in a strl: fccType, fccHandler, flags,
			// priority and language, initial frames, scale, rate, start;
			// strf, the stream's format, after it.
			if s := body[4:]; len(s) >= 8+36 && string(s[:4]) == "strh" && string(s[8:12]) == "vids" {
				h := s[8:]
				scale = binary.LittleEndian.Uint32(h[20:24])
				rate = binary.LittleEndian.Uint32(h[24:28])
				start = binary.LittleEndian.Uint32(h[28:32])
				if scale == 0 || rate == 0 {
					return 0, 0, 0, 0, nil, errNotRead
				}
				hn := uint64(binary.LittleEndian.Uint32(s[4:8]))
				if f := s[min(8+hn+hn&1, uint64(len(s))):]; len(f) >= 8 && string(f[:4]) == "strf" {
					if m := uint64(binary.LittleEndian.Uint32(f[4:8])); m <= uint64(len(f)-8) {
						strf = f[8 : 8+m]
					}
				}
				return stream, scale, rate, start, strf, nil
			}
		}
		step := 8 + n + n&1
		if step > uint64(len(b)) {
			break
		}
		b = b[step:]
	}
	return 0, 0, 0, 0, nil, errNotRead
}

// aviH264 says whether a video stream's format (a BITMAPINFOHEADER) is
// H.264, by its compression's code.
func aviH264(strf []byte) bool {
	if len(strf) < 20 {
		return false
	}
	switch string(bytes.ToUpper(strf[16:20])) {
	case "H264", "X264", "AVC1", "DAVC", "VSSH":
		return true
	}
	return false
}

// aviReorders says whether an AVI's H.264 may show pictures out of decode
// order: by the SPS after its format's header, else by the one in its
// first picture (the index's first entry of the stream, at its offset from
// the movi list's id, or from the file's start); true when neither has one.
func aviReorders(r io.ReaderAt, size int64, strf, idx1 []byte, ids [2]string, movi int64) bool {
	if len(strf) > 40 {
		if sps := h264SPS(strf[40:]); sps != nil {
			return h264Reorders(sps)
		}
	}
	for e := idx1; len(e) >= 16; e = e[16:] {
		if id := string(e[:4]); id != ids[0] && id != ids[1] {
			continue
		}
		off := int64(binary.LittleEndian.Uint32(e[8:12]))
		n := min(int64(binary.LittleEndian.Uint32(e[12:16])), maxFirstPicture)
		for _, at := range []int64{movi + off, off} {
			var head [4]byte
			if movi < 0 && at != off || at < 0 || at+8+n > size {
				continue
			}
			if _, err := r.ReadAt(head[:], at); err != nil || string(head[:]) != string(e[:4]) {
				continue
			}
			b := make([]byte, n)
			if _, err := r.ReadAt(b, at+8); err != nil && !errors.Is(err, io.EOF) {
				return true
			}
			if sps := h264SPS(b); sps != nil {
				return h264Reorders(sps)
			}
			return true
		}
		return true
	}
	return true
}
