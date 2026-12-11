package subtitles

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"runtime"
	"slices"
	"testing"
)

// ---- A small Matroska file, built here --------------------------------

func idBytes(id uint32) []byte {
	switch {
	case id > 0xFFFFFF:
		return []byte{byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)}
	case id > 0xFFFF:
		return []byte{byte(id >> 16), byte(id >> 8), byte(id)}
	case id > 0xFF:
		return []byte{byte(id >> 8), byte(id)}
	}
	return []byte{byte(id)}
}

// sizeBytes are a size on 8 bytes: positions don't move as sizes change.
func sizeBytes(n int64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, uint64(n))
	b[0] = 0x01
	return b
}

func el(id uint32, content ...[]byte) []byte {
	data := slices.Concat(content...)
	return slices.Concat(idBytes(id), sizeBytes(int64(len(data))), data)
}

func u32(v uint64) []byte { return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)} }

func blockBytes(track int, relative int16, frame []byte) []byte {
	return slices.Concat([]byte{byte(0x80 | track), byte(uint16(relative) >> 8), byte(relative), 0}, frame)
}

type line struct {
	cluster  int
	relative int16
	text     string
}

type fileOptions struct {
	codec     string
	encodings []byte
	frame     func(string) []byte
	tail      []byte
	// trackType is the second track's (a subtitle track's by default).
	trackType uint64
	// buttons puts a buttons track between the two, which ffmpeg leaves out.
	buttons bool
}

// mkvFile is a file of `clusters` clusters a second apart (ms ticks), a
// video block in each, the subtitle track's lines where given (each lasts
// half a second); after the clusters, o.tail (the Cues come first, so
// garbage there is only read by a reader that walks too far).
func mkvFile(clusters int, lines []line, o fileOptions) []byte {
	if o.codec == "" {
		o.codec = "S_TEXT/UTF8"
	}
	if o.trackType == 0 {
		o.trackType = 0x11
	}
	if o.frame == nil {
		o.frame = func(s string) []byte { return []byte(s) }
	}
	info := el(infoID, el(timestampScaleID, u32(1_000_000)))
	var buttons []byte
	if o.buttons {
		buttons = el(trackEntryID, el(trackNumberID, u32(3)), el(trackTypeID, u32(0x12)), el(codecIDID, []byte("B_VOBBTN")))
	}
	tracks := el(tracksID,
		el(trackEntryID, el(trackNumberID, u32(1)), el(trackTypeID, u32(1)), el(codecIDID, []byte("V_MPEG4/ISO/AVC"))),
		buttons,
		el(trackEntryID, el(trackNumberID, u32(2)), el(trackTypeID, u32(o.trackType)), el(codecIDID, []byte(o.codec)), o.encodings))
	var clusterBytes [][]byte
	for c := range clusters {
		parts := [][]byte{el(timestampID, u32(uint64(c*1000))), el(simpleBlockID, blockBytes(1, 0, make([]byte, 200)))}
		for _, l := range lines {
			if l.cluster == c {
				parts = append(parts, el(blockGroupID, el(blockID, blockBytes(2, l.relative, o.frame(l.text))), el(blockDurationID, u32(500))))
			}
		}
		clusterBytes = append(clusterBytes, el(clusterID, parts...))
	}
	seek := func(id uint32, at int) []byte {
		named := idBytes(id)
		named = append(make([]byte, 4-len(named)), named...)
		return el(seekID, el(seekIDID, named), el(seekPositionID, u32(uint64(at))))
	}
	seekHeadLength := len(el(seekHeadID, seek(0, 0), seek(0, 0), seek(0, 0)))
	infoAt := seekHeadLength
	tracksAt := infoAt + len(info)
	cuesAt := tracksAt + len(tracks)
	cuesOf := func(clustersAt int) []byte {
		var points [][]byte
		at := clustersAt
		for c := range clusters {
			if c%3 == 0 { // the index lists every third cluster
				points = append(points, el(cuePointID, el(cueTimeID, u32(uint64(c*1000))),
					el(cueTrackPositionsID, el(0xF7, u32(1)), el(cueClusterPositionID, u32(uint64(at))))))
			}
			at += len(clusterBytes[c])
		}
		return el(cuesID, points...)
	}
	cues := cuesOf(cuesAt + len(cuesOf(0)))
	seekHead := el(seekHeadID, seek(infoID, infoAt), seek(tracksID, tracksAt), seek(cuesID, cuesAt))
	segment := el(segmentID, seekHead, info, tracks, cues, slices.Concat(clusterBytes...), o.tail)
	return slices.Concat(el(ebmlID, el(0x4282, []byte("matroska"))), segment)
}

const noLimit = math.MaxInt64

func read(file []byte, from, to float64) (string, []Block, error) {
	return readMatroska(context.Background(), bytes.NewReader(file), int64(len(file)), 1, from, to, noLimit)
}

var someLines = []line{{1, 200, "one"}, {4, 100, "two"}, {4, 900, "three"}, {7, 0, "four"}, {12, 300, "five"}}

func texts(blocks []Block) []string {
	var out []string
	for _, b := range blocks {
		out = append(out, string(b.Data))
	}
	return out
}

// ---- What it reads -----------------------------------------------------

// A track ffmpeg leaves out (buttons) isn't counted: the subtitle track is
// at ffprobe's index.
func TestMatroskaTrackPlaceAsFFprobe(t *testing.T) {
	_, blocks, err := read(mkvFile(10, someLines, fileOptions{buttons: true}), 0, 3)
	if err != nil || !slices.Equal(texts(blocks), []string{"one"}) {
		t.Fatalf("%v %q", err, texts(blocks))
	}
}

func TestMatroskaOnlyTheStretch(t *testing.T) {
	codec, blocks, err := read(mkvFile(20, someLines, fileOptions{}), 4.5, 12)
	if err != nil || codec != "S_TEXT/UTF8" {
		t.Fatal(codec, err)
	}
	if got := texts(blocks); !slices.Equal(got, []string{"three", "four"}) {
		t.Fatal(got)
	}
	if blocks[0].Start != 4.9 || blocks[1].Start != 7 || blocks[0].Duration != 0.5 || blocks[1].Duration != 0.5 {
		t.Error(blocks)
	}
}

// A sparse track: it stops at the first cluster after the stretch, never
// reading on to the next line (garbage after the clusters proves it).
func TestMatroskaStopsAfterTheStretch(t *testing.T) {
	garbage := bytes.Repeat([]byte{0xFF}, 64)
	file := mkvFile(20, []line{{1, 0, "only"}}, fileOptions{tail: garbage})
	if _, blocks, err := read(file, 0, 3); err != nil || !slices.Equal(texts(blocks), []string{"only"}) {
		t.Fatal(texts(blocks), err)
	}
	// Reading to the end does reach the garbage, and gives up.
	if _, _, err := read(file, 0, 100); !errors.Is(err, errNotRead) {
		t.Error(err)
	}
}

func TestMatroskaWebVTT(t *testing.T) {
	codec, blocks, err := read(mkvFile(20, []line{{2, 0, "Hi\r\nthere"}, {3, 0, "a --> b"}}, fileOptions{}), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := string(webVTT(codec, blocks))
	if want := "WEBVTT\n\n00:00:02.000 --> 00:00:02.500\nHi\nthere\n\n00:00:03.000 --> 00:00:03.500\na -> b\n"; got != want {
		t.Errorf("%q", got)
	}
}

// PGS, zlib-compressed as mkvmerge stores it: each segment gets its .sup
// header, at the block's time.
func TestMatroskaPicturesCompressed(t *testing.T) {
	zl := el(contentEncodingsID, el(contentEncodingID, el(contentCompressionID, el(contentCompAlgoID, u32(0)))))
	compress := func(string) []byte {
		var b bytes.Buffer
		z := zlib.NewWriter(&b)
		z.Write([]byte{0x16, 0, 2, 0xAA, 0xBB, 0x80, 0, 0})
		z.Close()
		return b.Bytes()
	}
	codec, blocks, err := read(mkvFile(5, []line{{2, 0, "x"}}, fileOptions{codec: "S_HDMV/PGS", encodings: zl, frame: compress}), 0, 5)
	if err != nil || codec != "S_HDMV/PGS" {
		t.Fatal(codec, err)
	}
	got, err := sup(blocks)
	want := []byte{'P', 'G', 0, 2, 0xBF, 0x20, 0, 0, 0, 0, 0x16, 0, 2, 0xAA, 0xBB,
		'P', 'G', 0, 2, 0xBF, 0x20, 0, 0, 0, 0, 0x80, 0, 0}
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("% x %v", got, err)
	}
}

// Header stripping: the header given back to each block.
func TestMatroskaStrippedHeader(t *testing.T) {
	strip := el(contentEncodingsID, el(contentEncodingID, el(contentCompressionID, el(contentCompAlgoID, u32(3)),
		el(contentCompSettingsID, []byte("He")))))
	_, blocks, err := read(mkvFile(5, []line{{1, 0, "llo"}}, fileOptions{encodings: strip}), 0, 5)
	if err != nil || !slices.Equal(texts(blocks), []string{"Hello"}) {
		t.Error(texts(blocks), err)
	}
}

// Not Matroska, damaged, or not a subtitle track: not read here.
func TestMatroskaGivesUp(t *testing.T) {
	notMkv := []byte("not a matroska file at all")
	if _, _, err := read(notMkv, 0, 10); !errors.Is(err, errNotRead) || isMatroska(bytes.NewReader(notMkv)) {
		t.Error("not Matroska", err)
	}
	file := mkvFile(5, someLines, fileOptions{})
	if !isMatroska(bytes.NewReader(file)) {
		t.Error("isMatroska")
	}
	if _, _, err := readMatroska(context.Background(), bytes.NewReader(file), int64(len(file)), 0, 0, 10, noLimit); !errors.Is(err, errNotRead) {
		t.Error("the video track", err)
	}
	if _, _, err := read(file[:len(file)-10], 0, 10); !errors.Is(err, errNotRead) {
		t.Error("cut off inside its last cluster", err)
	}
	bzip := el(contentEncodingsID, el(contentEncodingID, el(contentCompressionID, el(contentCompAlgoID, u32(1)))))
	if _, _, err := read(mkvFile(5, someLines, fileOptions{encodings: bzip}), 0, 10); !errors.Is(err, errNotRead) {
		t.Error("bzip", err)
	}
}

// ---- Hostile files ------------------------------------------------------

// at is where the n-th element of that ID starts (its ID's first byte).
func at(file []byte, id uint32, n int) int {
	p := idBytes(id)
	for i := 0; i+len(p) <= len(file); i++ {
		if bytes.Equal(file[i:i+len(p)], p) {
			if n == 0 {
				return i
			}
			n--
		}
	}
	panic("no such element")
}

// claim says the element at `at` (its ID's first byte) is size bytes: its
// 8-byte size rewritten, nothing else.
func claim(file []byte, at int, id uint32, size int64) {
	copy(file[at+len(idBytes(id)):], sizeBytes(size))
}

// allocated is what f allocated, in bytes.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A cluster that claims 2^50 bytes, its Timestamp 1.9 GB: within its
// cluster, but not within the file. Refused, with nothing allocated for
// it.
func TestMatroskaHugeTimestampRefused(t *testing.T) {
	file := mkvFile(5, someLines, fileOptions{})
	cluster := at(file, clusterID, 0)
	claim(file, cluster, clusterID, 1<<50)
	claim(file, cluster+12, timestampID, 1_900_000_000)
	var err error
	if n := allocated(func() { _, _, err = read(file, 0, 10) }); !errors.Is(err, errNotRead) || n > 16<<20 {
		t.Error(err, n)
	}
}

// The same, the cluster within the file this time: a Timestamp is at
// most 8 bytes, never read longer.
func TestMatroskaLongTimestampRefused(t *testing.T) {
	file := mkvFile(5, someLines, fileOptions{})
	claim(file, at(file, clusterID, 0)+12, timestampID, 100)
	if _, _, err := read(file, 0, 10); !errors.Is(err, errNotRead) {
		t.Error(err)
	}
}

func TestMatroskaClusterPastTheFileRefused(t *testing.T) {
	file := mkvFile(5, someLines, fileOptions{})
	claim(file, at(file, clusterID, 0), clusterID, 1<<50)
	if _, _, err := read(file, 0, 10); !errors.Is(err, errNotRead) {
		t.Error(err)
	}
}

// A BlockGroup's BlockDuration of 1.9 GB, in a group and a cluster that
// claim enough to hold it: refused, nothing allocated for it.
func TestMatroskaHugeBlockDurationRefused(t *testing.T) {
	file := mkvFile(5, []line{{0, 0, "x"}}, fileOptions{})
	cluster := at(file, clusterID, 0)
	group := cluster + 12 + 13 + (9 + 204) // cluster header, Timestamp, video SimpleBlock
	duration := group + 9 + 9 + 5          // group header, Block (header, 4 + 1 bytes)
	if file[group] != blockGroupID || file[duration] != blockDurationID {
		t.Fatal("layout")
	}
	claim(file, cluster, clusterID, 1<<50)
	claim(file, group, blockGroupID, 1<<49)
	claim(file, duration, blockDurationID, 1_900_000_000)
	var err error
	if n := allocated(func() { _, _, err = read(file, 0, 10) }); !errors.Is(err, errNotRead) || n > 16<<20 {
		t.Error(err, n)
	}
}

// Kept blocks have a total limit, checked as they're read: past it, the
// stretch is given up (ffmpeg, within its own output limit).
func TestMatroskaKeptBlocksLimited(t *testing.T) {
	big := string(bytes.Repeat([]byte("a"), 1000))
	var lines []line
	for c := range 20 {
		lines = append(lines, line{c, 0, big})
	}
	file := mkvFile(20, lines, fileOptions{})
	readMax := func(from, to float64, max int64) ([]Block, error) {
		_, b, err := readMatroska(context.Background(), bytes.NewReader(file), int64(len(file)), 1, from, to, max)
		return b, err
	}
	if b, err := readMax(0, 30, 1<<20); err != nil || len(b) != 20 {
		t.Error(len(b), err)
	}
	if _, err := readMax(0, 30, 5000); !errors.Is(err, errNotRead) {
		t.Error(err)
	}
	if _, err := readMax(0, 30, 500); !errors.Is(err, errNotRead) {
		t.Error(err)
	}
	// It counts what was kept, not what was walked.
	if b, err := readMax(6, 9, 5000); err != nil || len(b) != 3 {
		t.Error(len(b), err)
	}
}

// cancelsAt is a file that cancels its context once read past a position.
type cancelsAt struct {
	*bytes.Reader
	at     int64
	cancel func()
}

func (c cancelsAt) ReadAt(p []byte, off int64) (int, error) {
	if off > c.at {
		c.cancel()
	}
	return c.Reader.ReadAt(p, off)
}

// The cancel (the time limit) is heeded inside one cluster: a single huge
// one of tiny elements doesn't run past it.
func TestMatroskaCancelledInsideACluster(t *testing.T) {
	voids := bytes.Repeat(el(voidID), 100_000)
	file := mkvFile(1, []line{{0, 0, "x"}}, fileOptions{})
	cluster := at(file, clusterID, 0)
	clusterSize := int64(len(file) - cluster - 12)
	file = append(file, voids...)
	claim(file, cluster, clusterID, clusterSize+int64(len(voids)))
	if _, _, err := read(file, 0, 10); err != nil {
		t.Fatal("a valid file, read whole:", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := cancelsAt{bytes.NewReader(file), int64(cluster) + 100_000, cancel}
	if _, _, err := readMatroska(ctx, r, int64(len(file)), 1, 0, 10, noLimit); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// FuzzMatroska reads damaged files: never a panic, never a block outside
// the stretch or over the limits.
func FuzzMatroska(f *testing.F) {
	f.Add(mkvFile(5, someLines, fileOptions{}), 0.0, 10.0)
	f.Add(mkvFile(8, someLines, fileOptions{codec: "S_TEXT/ASS"}), 3.0, 6.0)
	f.Add(mkvFile(3, []line{{1, 0, "x"}}, fileOptions{encodings: el(contentEncodingsID, el(contentEncodingID,
		el(contentCompressionID, el(contentCompAlgoID, u32(0)))))}), 0.0, 5.0)
	f.Fuzz(func(t *testing.T, file []byte, from, to float64) {
		if math.IsNaN(from) || math.IsNaN(to) || from < 0 || to <= from || to-from > MaxLength {
			return
		}
		codec, blocks, err := readMatroska(context.Background(), bytes.NewReader(file), int64(len(file)), 1, from, to, 1<<20)
		if err != nil {
			return
		}
		var kept int
		for _, b := range blocks {
			kept += len(b.Data) + blockOverhead
		}
		if kept > 1<<20 {
			t.Errorf("%d bytes kept", kept)
		}
		if matroskaCodecs[codec] {
			_, _ = sup(blocks)
		} else {
			_ = webVTT(codec, blocks)
		}
	})
}
