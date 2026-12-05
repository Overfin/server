package subtitles

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
)

// chunk is a RIFF chunk of that id around its parts.
func chunk(id string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	b := append([]byte(id), binary.LittleEndian.AppendUint32(nil, uint32(len(body)))...)
	b = append(b, body...)
	if len(body)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

// le32s is little-endian 32-bit words.
func le32s(v ...uint32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, x)
	}
	return b
}

// aviFile is an AVI whose first stream is its audio and second its video,
// at scale/rate 1001/24000, starting at frame start: 100 frames, a keyframe
// every 25, each frame followed by an audio chunk; without an index when
// noIndex.
func aviFile(start uint32, noIndex bool) []byte {
	strh := func(kind string) []byte {
		h := append([]byte(kind), make([]byte, 16)...)
		return chunk("strh", h, le32s(1001, 24000, start, 100), make([]byte, 24))
	}
	hdrl := chunk("LIST", []byte("hdrl"), chunk("avih", make([]byte, 56)),
		chunk("LIST", []byte("strl"), strh("auds"), chunk("strf", make([]byte, 18))),
		chunk("LIST", []byte("strl"), strh("vids"), chunk("strf", make([]byte, 40))))
	var movi, idx []byte
	for i := uint32(0); i < 100; i++ {
		flags := uint32(0)
		if i%25 == 0 {
			flags = aviKeyframe
		}
		idx = append(idx, "01dc"...)
		idx = append(idx, le32s(flags, uint32(len(movi)), 8)...)
		movi = append(movi, chunk("01dc", make([]byte, 8))...)
		idx = append(idx, "00wb"...)
		idx = append(idx, le32s(aviKeyframe, uint32(len(movi)), 4)...)
		movi = append(movi, chunk("00wb", make([]byte, 4))...)
	}
	parts := [][]byte{[]byte("AVI "), hdrl, chunk("LIST", []byte("movi"), movi)}
	if !noIndex {
		parts = append(parts, chunk("idx1", idx))
	}
	return chunk("RIFF", parts...)
}

// An AVI file's keyframes are its video stream's frames flagged in its
// index, at their place times its frame time, in ms; the audio's chunks
// aren't frames; a file without an index, or cut short, has none read.
func TestAVIKeyframes(t *testing.T) {
	ctx := context.Background()
	f := aviFile(0, false)
	// A keyframe every 25 frames of 1001/24000 s: 1.042708 s apart.
	if got, err := Keyframes(ctx, bytes.NewReader(f), int64(len(f))); err != nil || !slices.Equal(got, []int64{0, 1042, 2085, 3128}) {
		t.Errorf("keyframes: %v %v", got, err)
	}
	// A stream starting at frame 24 is a second late.
	f = aviFile(24, false)
	if got, err := Keyframes(ctx, bytes.NewReader(f), int64(len(f))); err != nil || !slices.Equal(got, []int64{1001, 2043, 3086, 4129}) {
		t.Errorf("starting later: %v %v", got, err)
	}
	f = aviFile(0, true)
	if _, err := Keyframes(ctx, bytes.NewReader(f), int64(len(f))); !errors.Is(err, ErrNoKeyframes) {
		t.Errorf("no index: %v", err)
	}
	f = aviFile(0, false)
	for _, cut := range []int{len(f) - 100, 200} {
		if _, err := Keyframes(ctx, bytes.NewReader(f[:cut]), int64(cut)); !errors.Is(err, ErrNoKeyframes) {
			t.Errorf("cut at %d: %v", cut, err)
		}
	}
}
