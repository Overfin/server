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
	return aviFileOf(start, noIndex, make([]byte, 40), make([]byte, 8))
}

// aviFileOf is aviFile with that video format (strf) and first picture.
// Index offsets count from the movi list's id, as the format says.
func aviFileOf(start uint32, noIndex bool, format, first []byte) []byte {
	strh := func(kind string) []byte {
		h := append([]byte(kind), make([]byte, 16)...)
		return chunk("strh", h, le32s(1001, 24000, start, 100), make([]byte, 24))
	}
	hdrl := chunk("LIST", []byte("hdrl"), chunk("avih", make([]byte, 56)),
		chunk("LIST", []byte("strl"), strh("auds"), chunk("strf", make([]byte, 18))),
		chunk("LIST", []byte("strl"), strh("vids"), chunk("strf", format)))
	var movi, idx []byte
	for i := uint32(0); i < 100; i++ {
		flags := uint32(0)
		if i%25 == 0 {
			flags = aviKeyframe
		}
		picture := make([]byte, 8)
		if i == 0 {
			picture = first
		}
		idx = append(idx, "01dc"...)
		idx = append(idx, le32s(flags, uint32(4+len(movi)), uint32(len(picture)))...)
		movi = append(movi, chunk("01dc", picture)...)
		idx = append(idx, "00wb"...)
		idx = append(idx, le32s(aviKeyframe, uint32(4+len(movi)), 4)...)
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

// An H.264 AVI is remuxed only when its pictures are never shown out of
// decode order: its SPS, after its format's header or in its first
// picture, says none is reordered. Else, or with no SPS, its keyframes
// aren't read, and it's transcoded.
func TestAVIKeyframesH264(t *testing.T) {
	ctx := context.Background()
	format := func(extra []byte) []byte {
		f := make([]byte, 40)
		copy(f[16:20], "H264")
		return append(f, extra...)
	}
	annexB := func(nals ...[]byte) []byte {
		var b []byte
		for _, n := range nals {
			b = append(append(b, 0, 0, 0, 1), n...)
		}
		return b
	}
	slice := []byte{0x65, 0x88, 0x84}
	for _, c := range []struct {
		name          string
		format, first []byte
		read          bool
	}{
		{"its SPS in its format, reordering", format(annexB(spsReordering)), annexB(slice), false},
		{"its SPS in its first picture, none reordered", format(nil), annexB(spsNotReordering, slice), true},
		{"its SPS in its first picture, reordering", format(nil), annexB(spsReordering, slice), false},
		{"no SPS", format(nil), annexB(slice), false},
		{"not H.264", make([]byte, 40), annexB(spsReordering, slice), true},
	} {
		f := aviFileOf(0, false, c.format, c.first)
		got, err := Keyframes(ctx, bytes.NewReader(f), int64(len(f)))
		if c.read && (err != nil || !slices.Equal(got, []int64{0, 1042, 2085, 3128})) || !c.read && !errors.Is(err, ErrNoKeyframes) {
			t.Errorf("%s: %v %v", c.name, got, err)
		}
	}
}

// An AVI of more than one RIFF (OpenDML, past 1 GB): its idx1 covers the
// first RIFF's frames alone, so its keyframes aren't read.
func TestAVIOpenDML(t *testing.T) {
	f := aviFile(0, false)
	if _, err := aviKeyframes(context.Background(), bytes.NewReader(f), int64(len(f))); err != nil {
		t.Fatalf("one RIFF: %v", err)
	}
	var movi []byte
	for range 100 {
		movi = append(movi, chunk("01dc", make([]byte, 8))...)
	}
	f = append(f, chunk("RIFF", []byte("AVIX"), chunk("LIST", []byte("movi"), movi))...)
	if got, err := aviKeyframes(context.Background(), bytes.NewReader(f), int64(len(f))); !errors.Is(err, errNotRead) {
		t.Errorf("AVIX: %v %v", got, err)
	}
}
