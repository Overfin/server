package subtitles

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"slices"
	"testing"
)

// box is an MP4 box of that type around its parts.
func box(kind string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(body)))
	return append(append(b, kind...), body...)
}

// u32s is big-endian 32-bit words.
func u32s(v ...uint32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.BigEndian.AppendUint32(b, x)
	}
	return b
}

// mp4Options shapes a test MP4.
type mp4Options struct {
	noSync     bool     // no stss: every sample a keyframe
	fragmented bool     // an mvex in its moov
	coverFirst bool     // a one-picture video track (cover art) before the film's
	edit       []uint32 // pairs of an edit's duration and media time
}

// mp4File is an MP4 whose video track, at timescale 24000, has 240 samples
// of 1001 ticks (10 s at 23.976 fps), a keyframe every 48 samples, and
// B-frames shown 2002 ticks after they're decoded; its moov comes last,
// after its media.
func mp4File(o mp4Options) []byte {
	full := func(kind string, parts ...[]byte) []byte { return box(kind, append([][]byte{u32s(0)}, parts...)...) }
	mvhd := full("mvhd", u32s(0, 0, 1000, 10_000))
	var syncs []uint32
	for s := uint32(1); s <= 240; s += 48 {
		syncs = append(syncs, s)
	}
	stbl := [][]byte{full("stts", u32s(1, 240, 1001)), full("ctts", u32s(1, 240, 2002))}
	if !o.noSync {
		stbl = append(stbl, full("stss", u32s(uint32(len(syncs))), u32s(syncs...)))
	}
	trak := func(handler string, stbl ...[]byte) []byte {
		var edts []byte
		if o.edit != nil && handler == "vide" {
			var entries []uint32
			for i := 0; i+1 < len(o.edit); i += 2 {
				entries = append(entries, o.edit[i], o.edit[i+1], 1<<16) // at normal rate
			}
			edts = box("edts", full("elst", u32s(uint32(len(entries)/3)), u32s(entries...)))
		}
		return box("trak", edts, box("mdia",
			full("mdhd", u32s(0, 0, 24000, 240_240)),
			full("hdlr", u32s(0), []byte(handler), make([]byte, 12)),
			box("minf", box("stbl", stbl...))))
	}
	var traks [][]byte
	if o.coverFirst {
		traks = append(traks, trak("vide", full("stts", u32s(1, 1, 1)), full("stss", u32s(1, 1))))
	}
	traks = append(traks, trak("soun", full("stts", u32s(1, 470, 1024))), trak("vide", stbl...))
	moov := [][]byte{mvhd}
	if o.fragmented {
		moov = append(moov, box("mvex"))
	}
	moov = append(moov, traks...)
	return bytes.Join([][]byte{box("ftyp", []byte("isom"), u32s(512)), box("mdat", make([]byte, 4096)), box("moov", moov...)}, nil)
}

// An MP4 file's keyframes are its video track's sync samples, shown at
// their decode time plus their offset and the edit list's shift, in ms; a
// cover picture isn't the video; a fragmented file, or one with every
// sample a keyframe, has none read.
func TestMP4Keyframes(t *testing.T) {
	ctx := context.Background()
	read := func(o mp4Options) ([]int64, error) {
		f := mp4File(o)
		return Keyframes(ctx, bytes.NewReader(f), int64(len(f)))
	}
	// 48 samples of 1001/24000 s: 2.002 s apart, shown 2002 ticks
	// (83 ms) later.
	want := []int64{83, 2085, 4087, 6089, 8091}
	if got, err := read(mp4Options{}); err != nil || !slices.Equal(got, want) {
		t.Errorf("keyframes: %v %v", got, err)
	}
	if got, err := read(mp4Options{coverFirst: true}); err != nil || !slices.Equal(got, want) {
		t.Errorf("after a cover picture: %v %v", got, err)
	}
	// The edit list starts the track where its first picture is shown
	// (media time 2002): what ffmpeg shows at 0.
	if got, err := read(mp4Options{edit: []uint32{10_000, 2002}}); err != nil || !slices.Equal(got, []int64{0, 2002, 4004, 6006, 8008}) {
		t.Errorf("with an edit: %v %v", got, err)
	}
	// An empty edit of 1 s (movie timescale 1000) first: everything 1 s later.
	if got, err := read(mp4Options{edit: []uint32{1000, 0xFFFFFFFF, 10_000, 2002}}); err != nil || !slices.Equal(got, []int64{1000, 3002, 5004, 7006, 9008}) {
		t.Errorf("with an empty edit: %v %v", got, err)
	}
	for name, o := range map[string]mp4Options{"fragmented": {fragmented: true}, "no stss": {noSync: true}} {
		if _, err := read(o); !errors.Is(err, ErrNoKeyframes) {
			t.Errorf("%s: %v", name, err)
		}
	}
	f := mp4File(mp4Options{})
	for _, cut := range []int{len(f) - 100, 40} {
		if _, err := Keyframes(ctx, bytes.NewReader(f[:cut]), int64(cut)); !errors.Is(err, ErrNoKeyframes) {
			t.Errorf("cut at %d: %v", cut, err)
		}
	}
}

// A moov whose sync table claims more keyframes than are kept is refused
// without taking several times its size in memory: the tables are read
// where they are.
func TestMP4TablesReadInPlace(t *testing.T) {
	n := 2_000_000
	stss := make([]byte, 8+4*n)
	binary.BigEndian.PutUint32(stss[4:], uint32(n))
	for i := range n {
		binary.BigEndian.PutUint32(stss[8+4*i:], uint32(i+1))
	}
	stts := append(make([]byte, 4), binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, 1), uint32(n)), 1)...)
	hdlr := append(append(make([]byte, 8), "vide"...), make([]byte, 12)...)
	mdhd := make([]byte, 24)
	binary.BigEndian.PutUint32(mdhd[12:], 1000)
	trak := box("trak", box("mdia", box("hdlr", hdlr), box("mdhd", mdhd), box("minf", box("stbl", box("stts", stts), box("stss", stss)))))
	f := append(box("ftyp", []byte("isom")), box("moov", trak)...)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := Keyframes(context.Background(), bytes.NewReader(f), int64(len(f)))
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Error("read")
	}
	if took := after.TotalAlloc - before.TotalAlloc; took > 3*uint64(len(f)) {
		t.Errorf("a %d MB file took %d MB", len(f)>>20, took>>20)
	}
}

// A keyframe whose time in ms overflows (timescale 1, samples 2^31 apart,
// a keyframe at sample 2^23+1) makes the file's keyframes unreadable: it
// came out negative, which the store refused, failing every pass of the
// copy keeper.
func TestMP4KeyframesOverflow(t *testing.T) {
	full := func(kind string, parts ...[]byte) []byte { return box(kind, append([][]byte{u32s(0)}, parts...)...) }
	trak := box("trak", box("mdia",
		full("mdhd", u32s(0, 0, 1, 0xFFFFFFFF)),
		full("hdlr", u32s(0), []byte("vide"), make([]byte, 12)),
		box("minf", box("stbl", full("stts", u32s(1, 0xFFFFFFFF, 1<<31)), full("stss", u32s(2, 1, 1<<23+1))))))
	f := bytes.Join([][]byte{box("ftyp", []byte("isom"), u32s(512)), box("moov", full("mvhd", u32s(0, 0, 1, 0xFFFFFFFF)), trak)}, nil)
	got, err := Keyframes(context.Background(), bytes.NewReader(f), int64(len(f)))
	for _, k := range got {
		if k < 0 {
			t.Fatalf("a negative keyframe: %v", got)
		}
	}
	if err == nil {
		t.Errorf("read: %v", got)
	}
}

// A keyframe whose decode time passes int64's (samples 2^32-1 ticks apart,
// one at sample 2^32-1) makes the file's keyframes unreadable: it isn't
// left out quietly, the others kept as if they were all.
func TestMP4KeyframesPastInt64(t *testing.T) {
	full := func(kind string, parts ...[]byte) []byte { return box(kind, append([][]byte{u32s(0)}, parts...)...) }
	trak := box("trak", box("mdia",
		full("mdhd", u32s(0, 0, 1000, 0xFFFFFFFF)),
		full("hdlr", u32s(0), []byte("vide"), make([]byte, 12)),
		box("minf", box("stbl", full("stts", u32s(1, 0xFFFFFFFF, 0xFFFFFFFF)), full("stss", u32s(3, 1, 2, 0xFFFFFFFF))))))
	f := bytes.Join([][]byte{box("ftyp", []byte("isom"), u32s(512)), box("moov", full("mvhd", u32s(0, 0, 1000, 0xFFFFFFFF)), trak)}, nil)
	if got, err := Keyframes(context.Background(), bytes.NewReader(f), int64(len(f))); err == nil {
		t.Errorf("read: %v", got)
	}
}
