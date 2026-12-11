package subtitles

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"io"
)

// Block is one subtitle block of a Matroska track: when it starts and how
// long it lasts (seconds; 0 when the file doesn't say), and its data.
type Block struct {
	Start, Duration float64
	Data            []byte
}

// Element IDs, as the Matroska specification numbers them.
const (
	ebmlID                = 0x1A45DFA3
	segmentID             = 0x18538067
	seekHeadID            = 0x114D9B74
	seekID                = 0x4DBB
	seekIDID              = 0x53AB
	seekPositionID        = 0x53AC
	infoID                = 0x1549A966
	timestampScaleID      = 0x2AD7B1
	tracksID              = 0x1654AE6B
	trackEntryID          = 0xAE
	trackTypeID           = 0x83
	codecIDID             = 0x86
	contentEncodingsID    = 0x6D80
	contentEncodingID     = 0x6240
	contentEncodingTypeID = 0x5033
	contentEncodingScope  = 0x5032
	contentCompressionID  = 0x5034
	contentCompAlgoID     = 0x4254
	contentCompSettingsID = 0x4255
	trackNumberID         = 0xD7
	cuesID                = 0x1C53BB6B
	cuePointID            = 0xBB
	cueTimeID             = 0xB3
	cueTrackPositionsID   = 0xB7
	cueClusterPositionID  = 0xF1
	clusterID             = 0x1F43B675
	timestampID           = 0xE7
	simpleBlockID         = 0xA3
	blockGroupID          = 0xA0
	blockID               = 0xA1
	blockDurationID       = 0x9B
	voidID                = 0xEC
)

// Limits: the file is untrusted, so every size it claims is checked
// against what holds it and against these.
const (
	subtitleTrackType = 0x11
	audioTrackType    = 0x02
	maxHeader         = 16 << 20 // SeekHead, Info, Tracks
	maxCues           = 64 << 20
	maxBlock          = 4 << 20  // one subtitle block, as stored
	maxFrame          = 16 << 20 // one subtitle block, uncompressed
	maxRead           = 4 << 30  // bytes walked for one stretch, at most
	// blockOverhead is what each kept block counts for beyond its data.
	blockOverhead = 64
)

// errNotRead is a file this reader doesn't read, or gives up on: damaged,
// hostile, of a kind it doesn't handle, or a stretch too heavy. ffmpeg
// reads it instead.
var errNotRead = errors.New("subtitles: not read from the Matroska index")

// isMatroska says whether a file starts as Matroska (and WebM) files do:
// with an EBML header.
func isMatroska(r io.ReaderAt) bool {
	var b [4]byte
	_, err := r.ReadAt(b[:], 0)
	return err == nil && b == [4]byte{0x1A, 0x45, 0xDF, 0xA3}
}

// readMatroska reads the blocks of the file's track at place (its place
// among the file's tracks, which is ffprobe's stream index) that start in
// [from, to) seconds, and the track's codec. It starts at the cluster the
// file's index (Cues) lists at or before from, and stops at the first
// cluster after to, whatever the track holds: ffmpeg can't stop on a
// sparse track (forced subtitles, a few lines a film) and reads such a
// file to its end for every stretch.
//
// It gives errNotRead for anything it doesn't read (ffmpeg reads it then),
// including blocks kept weighing more than maxKept bytes (their data and
// a little for each), and ctx's error once ctx ends.
func readMatroska(ctx context.Context, file io.ReaderAt, size int64, place int, from, to float64, maxKept int64) (string, []Block, error) {
	m := &mkv{r: &fileReader{ra: file, size: size}, ctx: ctx, maxKept: maxKept}
	codec, blocks, err := m.walk(place, from, to)
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if err != nil {
		return "", nil, errNotRead
	}
	return codec, blocks, nil
}

// mkv is one stretch's read: the file, and what it has kept so far.
type mkv struct {
	r       *fileReader
	ctx     context.Context
	maxKept int64
	kept    int64
	blocks  []Block
	// The track read: its number, how its blocks are stored, and the
	// stretch in the file's ticks.
	number          uint64
	stored          stored
	scale           uint64
	fromTick, toTck float64
	// audio reads an audio track for AudioFrom: no block is kept, found
	// says one starts at or after from.
	audio, found bool
}

// layout is where a file's segment starts and where its Info, Tracks and
// Cues are, from its SeekHeads, and how long a tick is (ns).
type layout struct {
	segmentStart             int64
	infoAt, tracksAt, cuesAt int64
	scale                    uint64
}

// readLayout reads a file's EBML header, its segment's start and its
// SeekHeads, then its Info for the tick's length.
func readLayout(r *fileReader) (layout, error) {
	// The EBML header, then the segment, whose positions count from its data.
	id, size, err := r.header()
	if err != nil || id != ebmlID || size < 0 {
		return layout{}, errNotRead
	}
	r.pos += size
	if id, _, err = r.header(); err != nil || id != segmentID {
		return layout{}, errNotRead
	}
	segmentStart := r.pos

	// The SeekHead says where Info, Tracks and Cues are: the segment's
	// first element, after padding if any.
	id, size, err = r.header()
	for err == nil && id == voidID && size >= 0 {
		r.pos += size
		id, size, err = r.header()
	}
	if err != nil || id != seekHeadID || size < 0 || size > maxHeader {
		return layout{}, errNotRead
	}
	head, err := r.bytes(size, maxHeader)
	if err != nil {
		return layout{}, err
	}
	// Some muxers keep the rest in more SeekHeads, which one names after
	// the other: followed, four at most, none twice.
	where := map[uint32]int64{}
	seen := map[int64]bool{segmentStart: true}
	next, err := seeks(head, segmentStart, where)
	for n := 0; err == nil && n < 4 && next >= 0 && !seen[next]; n++ {
		if _, ok := where[cuesID]; ok {
			break
		}
		seen[next] = true
		var more []byte
		if more, err = r.elementAt(next, seekHeadID, maxHeader); err == nil {
			next, err = seeks(more, segmentStart, where)
		}
	}
	if err != nil {
		return layout{}, err
	}
	l := layout{segmentStart: segmentStart, scale: 1_000_000}
	var ok1, ok2, ok3 bool
	l.infoAt, ok1 = where[infoID]
	l.tracksAt, ok2 = where[tracksID]
	l.cuesAt, ok3 = where[cuesID]
	if !ok1 || !ok2 || !ok3 {
		return layout{}, errNotRead
	}

	// Info: how long a tick is (ns).
	info, err := r.elementAt(l.infoAt, infoID, maxHeader)
	if err != nil {
		return layout{}, err
	}
	if err := eachChild(info, func(id uint32, data []byte) error {
		if id == timestampScaleID {
			v, err := uintOf(data)
			l.scale = v
			return err
		}
		return nil
	}); err != nil || l.scale == 0 {
		return layout{}, errNotRead
	}
	return l, nil
}

// aStream says whether ffmpeg makes a stream of a track entry, which
// ffprobe's stream index counts: one with a codec, of a type it reads
// (video, audio, subtitles, metadata); not buttons, a logo, a complex or
// a control track.
func aStream(entry []byte) bool {
	var kind uint64
	codec := false
	_ = eachChild(entry, func(id uint32, data []byte) error {
		switch id {
		case trackTypeID:
			kind, _ = uintOf(data)
		case codecIDID:
			codec = len(bytes.TrimRight(data, "\x00")) > 0
		}
		return nil
	})
	return codec && (kind == videoTrackType || kind == audioTrackType || kind == subtitleTrackType || kind == 0x21)
}

func (m *mkv) walk(place int, from, to float64) (string, []Block, error) {
	r := m.r
	l, err := readLayout(r)
	if err != nil {
		return "", nil, err
	}
	segmentStart, cuesAt := l.segmentStart, l.cuesAt
	m.scale = l.scale

	// Tracks: the one at that place, a subtitle track, and how its blocks
	// are stored.
	tracks, err := r.elementAt(l.tracksAt, tracksID, maxHeader)
	if err != nil {
		return "", nil, err
	}
	var entry []byte
	n := 0
	if err := eachChild(tracks, func(id uint32, data []byte) error {
		if id == trackEntryID && aStream(data) {
			if n == place {
				entry = data
			}
			n++
		}
		return nil
	}); err != nil || entry == nil {
		return "", nil, errNotRead
	}
	var kind uint64
	var codec string
	var encodings []byte
	if err := eachChild(entry, func(id uint32, data []byte) error {
		var err error
		switch id {
		case trackNumberID:
			m.number, err = uintOf(data)
		case trackTypeID:
			kind, err = uintOf(data)
		case codecIDID:
			codec = string(bytes.TrimRight(data, "\x00"))
		case contentEncodingsID:
			encodings = data
		}
		return err
	}); err != nil || m.number == 0 {
		return "", nil, errNotRead
	}
	want := uint64(subtitleTrackType)
	if m.audio {
		want = audioTrackType
	}
	if kind != want {
		return "", nil, errNotRead
	}
	if encodings != nil && !m.audio {
		if m.stored, err = storedAs(encodings); err != nil {
			return "", nil, err
		}
	}

	// Cues: the cluster to start from, the last the index lists at or
	// before from, else its first.
	m.fromTick = from * 1e9 / float64(m.scale)
	m.toTck = to * 1e9 / float64(m.scale)
	cues, err := r.elementAt(cuesAt, cuesID, maxCues)
	if err != nil {
		return "", nil, err
	}
	start, first := int64(-1), int64(-1)
	startTime, firstTime := -1.0, -1.0
	if err := eachChild(cues, func(id uint32, point []byte) error {
		if id != cuePointID {
			return nil
		}
		time, pos := -1.0, int64(-1)
		if err := eachChild(point, func(id uint32, data []byte) error {
			switch {
			case id == cueTimeID:
				v, err := uintOf(data)
				time = float64(v)
				return err
			case id == cueTrackPositionsID && pos < 0:
				return eachChild(data, func(id uint32, data []byte) error {
					if id == cueClusterPositionID {
						v, err := uintOf(data)
						if v > maxPosition {
							return errNotRead
						}
						pos = int64(v)
						return err
					}
					return nil
				})
			}
			return nil
		}); err != nil {
			return err
		}
		if time < 0 || pos < 0 {
			return nil
		}
		if time <= m.fromTick && time > startTime {
			start, startTime = segmentStart+pos, time
		}
		if firstTime < 0 || time < firstTime {
			first, firstTime = segmentStart+pos, time
		}
		return nil
	}); err != nil {
		return "", nil, err
	}
	if start < 0 {
		start = first
	}
	if start < 0 || start > r.size {
		return "", nil, errNotRead
	}

	// The clusters from there, until one starts after to.
	r.pos = start
	var walked int64
	for r.pos < r.size {
		if err := m.ctx.Err(); err != nil {
			return "", nil, err
		}
		at := r.pos
		id, size, err := r.header()
		// A cluster of unknown size (streamed files) isn't read here; an
		// element larger than what's left of the file is damaged, or
		// hostile.
		if err != nil || size < 0 || size > r.size-r.pos {
			return "", nil, errNotRead
		}
		end := r.pos + size
		if id != clusterID {
			r.pos = end
			continue
		}
		done, err := m.cluster(end, at, walked)
		if err != nil {
			return "", nil, err
		}
		if done || m.found {
			return codec, m.blocks, nil
		}
		walked += end - at
		if walked > maxRead {
			return "", nil, errNotRead
		}
		r.pos = end
	}
	return codec, m.blocks, nil
}

// maxPosition is the largest position a file may name: positions are
// added to the segment's start, and must not overflow.
const maxPosition = 1 << 62

// cluster reads one cluster's elements, up to end; done when its
// timestamp is past the stretch.
func (m *mkv) cluster(end, at, walked int64) (done bool, err error) {
	r := m.r
	clusterTime := -1.0
	for r.pos < end {
		// Within a cluster too: one huge cluster of tiny elements must
		// neither outlast the time limit nor maxRead.
		if err := m.ctx.Err(); err != nil {
			return false, err
		}
		if walked+(r.pos-at) > maxRead {
			return false, errNotRead
		}
		id, size, err := r.header()
		if err != nil || size < 0 || size > end-r.pos {
			return false, errNotRead
		}
		childEnd := r.pos + size
		switch id {
		case timestampID:
			b, err := r.bytes(size, 8)
			if err != nil {
				return false, err
			}
			v, _ := uintOf(b)
			clusterTime = float64(v)
			if clusterTime > m.toTck {
				return true, nil
			}
		case simpleBlockID:
			if clusterTime < 0 {
				return false, errNotRead
			}
			if err := m.block(size, clusterTime, -1); err != nil {
				return false, err
			}
			if m.found {
				return true, nil
			}
		case blockGroupID:
			if clusterTime < 0 {
				return false, errNotRead
			}
			if err := m.group(childEnd, clusterTime); err != nil {
				return false, err
			}
			if m.found {
				return true, nil
			}
		}
		r.pos = childEnd
	}
	return false, nil
}

// group reads a BlockGroup: its Block, when it's the track's, and its
// BlockDuration. Another track's group is left at its block's first bytes.
func (m *mkv) group(end int64, clusterTime float64) error {
	r := m.r
	blockAt, blockSize := int64(-1), int64(0)
	duration := -1.0
	for r.pos < end {
		if err := m.ctx.Err(); err != nil {
			return err
		}
		id, size, err := r.header()
		if err != nil || size < 0 || size > end-r.pos {
			return errNotRead
		}
		next := r.pos + size
		switch id {
		case blockID:
			b, err := r.peek(8)
			if err != nil {
				return err
			}
			track, _, _, err := vint(b)
			if err != nil {
				return err
			}
			if track != m.number {
				return nil
			}
			blockAt, blockSize = r.pos, size
		case blockDurationID:
			b, err := r.bytes(size, 8)
			if err != nil {
				return err
			}
			v, _ := uintOf(b)
			duration = float64(v)
		}
		r.pos = next
	}
	if blockAt < 0 {
		return nil
	}
	r.pos = blockAt
	return m.block(blockSize, clusterTime, duration)
}

// block reads a block's header and, when it's the track's and starts in
// the stretch, its frame; others are skipped unread. duration is in
// ticks, negative when not given.
func (m *mkv) block(size int64, clusterTime, duration float64) error {
	r := m.r
	h, err := r.peek(11)
	if err != nil {
		return err
	}
	track, n, _, err := vint(h)
	if err != nil {
		return err
	}
	if track != m.number {
		return nil
	}
	if len(h) < n+3 {
		return errNotRead
	}
	relative := int16(uint16(h[n])<<8 | uint16(h[n+1]))
	if m.audio {
		// Its frames aren't read: only when it starts.
		if clusterTime+float64(relative) >= m.fromTick {
			m.found = true
		}
		return nil
	}
	flags := h[n+2]
	headerLength := int64(n + 3)
	length := size - headerLength
	if flags&0x06 != 0 || length < 0 || length > maxBlock {
		return nil // laced: not for subtitles
	}
	time := clusterTime + float64(relative)
	if time < m.fromTick || time >= m.toTck {
		return nil
	}
	// The stretch's limit, before the block is read (as stored) and once
	// it's whole (inflated, its stripped header back).
	if length > m.maxKept-m.kept-blockOverhead {
		return errNotRead
	}
	r.pos += headerLength
	data, err := r.bytes(length, maxBlock)
	if err != nil {
		return err
	}
	frame, err := m.stored.frame(data)
	if err != nil {
		return err
	}
	m.kept += int64(len(frame)) + blockOverhead
	if m.kept > m.maxKept {
		return errNotRead
	}
	scale := float64(m.scale)
	b := Block{Start: time * scale / 1e9, Data: frame}
	if duration >= 0 {
		b.Duration = duration * scale / 1e9
	}
	m.blocks = append(m.blocks, b)
	return nil
}

// seeks reads a SeekHead's entries: which element is where, and where the
// SeekHead it names is, if any (-1).
func seeks(head []byte, segmentStart int64, where map[uint32]int64) (int64, error) {
	next := int64(-1)
	err := eachChild(head, func(id uint32, seek []byte) error {
		if id != seekID {
			return nil
		}
		var named uint64
		pos := int64(-1)
		if err := eachChild(seek, func(id uint32, data []byte) error {
			var err error
			switch id {
			case seekIDID:
				named, err = uintOf(data)
			case seekPositionID:
				var v uint64
				v, err = uintOf(data)
				if v > maxPosition {
					return errNotRead
				}
				pos = int64(v)
			}
			return err
		}); err != nil {
			return err
		}
		switch {
		case pos < 0 || named == 0:
		case named == seekHeadID:
			if next < 0 {
				next = segmentStart + pos
			}
		default:
			if _, ok := where[uint32(named)]; !ok && named <= 0xFFFFFFFF {
				where[uint32(named)] = segmentStart + pos
			}
		}
		return nil
	})
	return next, err
}

// stored is how a track's blocks are stored: as they are, after a header
// taken off (stripped), or compressed with zlib.
type stored struct {
	stripped []byte
	zlib     bool
}

// storedAs reads a track's ContentEncodings: compression of its frames by
// zlib or by header stripping. Anything else (encryption, other
// compressions, more than one encoding) isn't read here.
func storedAs(encodings []byte) (stored, error) {
	var s stored
	count := 0
	err := eachChild(encodings, func(id uint32, encoding []byte) error {
		if id != contentEncodingID || count > 0 {
			return errNotRead
		}
		count++
		var kind, algo uint64
		scope := uint64(1)
		var settings []byte
		compressed := false
		if err := eachChild(encoding, func(id uint32, data []byte) error {
			var err error
			switch id {
			case contentEncodingTypeID:
				kind, err = uintOf(data)
			case contentEncodingScope:
				scope, err = uintOf(data)
			case contentCompressionID:
				compressed = true
				err = eachChild(data, func(id uint32, data []byte) error {
					var err error
					switch id {
					case contentCompAlgoID:
						algo, err = uintOf(data)
					case contentCompSettingsID:
						settings = data
					}
					return err
				})
			}
			return err
		}); err != nil {
			return err
		}
		if kind != 0 || !compressed || scope != 1 {
			return errNotRead
		}
		switch algo {
		case 0:
			s.zlib = true
		case 3:
			s.stripped = settings
		default:
			return errNotRead
		}
		return nil
	})
	return s, err
}

// frame is a block's data as it was before it was stored.
func (s stored) frame(data []byte) ([]byte, error) {
	if s.zlib {
		z, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, errNotRead
		}
		defer z.Close()
		out, err := io.ReadAll(io.LimitReader(z, maxFrame+1))
		if err != nil || len(out) > maxFrame {
			return nil, errNotRead
		}
		return out, nil
	}
	if len(s.stripped) == 0 {
		return data, nil
	}
	return append(append(make([]byte, 0, len(s.stripped)+len(data)), s.stripped...), data...), nil
}

// ---- EBML -------------------------------------------------------------

// vint reads a variable-size integer at b's start, its marker bit taken
// off: its value, its length, and whether every value bit was set (an
// unknown size).
func vint(b []byte) (v uint64, n int, allOnes bool, err error) {
	if len(b) == 0 {
		return 0, 0, false, errNotRead
	}
	first := b[0]
	n = 1
	for n <= 8 && first&(0x80>>(n-1)) == 0 {
		n++
	}
	if n > 8 || len(b) < n {
		return 0, 0, false, errNotRead
	}
	v = uint64(first & (0xFF >> n))
	allOnes = v == uint64(0xFF>>n)
	for i := 1; i < n; i++ {
		allOnes = allOnes && b[i] == 0xFF
		v = v<<8 | uint64(b[i])
	}
	return v, n, allOnes, nil
}

// header reads an element's ID (with its marker, as IDs are written) and
// its size (-1 when unknown) at b's start, and how many bytes they take.
func header(b []byte) (id uint32, size int64, n int, err error) {
	if len(b) == 0 {
		return 0, 0, 0, errNotRead
	}
	switch first := b[0]; {
	case first >= 0x80:
		n = 1
	case first >= 0x40:
		n = 2
	case first >= 0x20:
		n = 3
	case first >= 0x10:
		n = 4
	default:
		return 0, 0, 0, errNotRead
	}
	if len(b) < n {
		return 0, 0, 0, errNotRead
	}
	for _, c := range b[:n] {
		id = id<<8 | uint32(c)
	}
	v, m, unknown, err := vint(b[n:])
	if err != nil {
		return 0, 0, 0, err
	}
	if unknown {
		return id, -1, n + m, nil
	}
	if v > 1<<62 {
		return 0, 0, 0, errNotRead
	}
	return id, int64(v), n + m, nil
}

// eachChild calls each with the elements inside data, all of known size
// within it, and stops at its first error.
func eachChild(data []byte, each func(id uint32, data []byte) error) error {
	for len(data) > 0 {
		id, size, n, err := header(data)
		if err != nil || size < 0 || size > int64(len(data)-n) {
			return errNotRead
		}
		if err := each(id, data[n:n+int(size)]); err != nil {
			return err
		}
		data = data[n+int(size):]
	}
	return nil
}

// uintOf reads an unsigned integer element, at most 8 bytes.
func uintOf(data []byte) (uint64, error) {
	if len(data) > 8 {
		return 0, errNotRead
	}
	var v uint64
	for _, b := range data {
		v = v<<8 | uint64(b)
	}
	return v, nil
}

// fileReader reads a file at a position, through a buffer: the walk reads
// many small headers.
type fileReader struct {
	ra    io.ReaderAt
	size  int64
	pos   int64
	buf   []byte
	bufAt int64
	// failed is the first read the file itself failed (an I/O error, not
	// its end): what was read then says nothing of the file.
	failed error
}

// readAt reads at off, noting a failed read (see failed).
func (r *fileReader) readAt(b []byte, off int64) (int, error) {
	n, err := r.ra.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) && r.failed == nil {
		r.failed = err
	}
	return n, err
}

// peek gives up to n bytes at the position, fewer only at the file's end,
// without moving it.
func (r *fileReader) peek(n int) ([]byte, error) {
	if r.pos < 0 || r.pos >= r.size {
		return nil, errNotRead
	}
	if r.pos >= r.bufAt && r.pos+int64(n) <= r.bufAt+int64(len(r.buf)) {
		return r.buf[r.pos-r.bufAt : r.pos-r.bufAt+int64(n)], nil
	}
	if cap(r.buf) == 0 {
		r.buf = make([]byte, 0, 64<<10)
	}
	want := int64(cap(r.buf))
	if left := r.size - r.pos; left < want {
		want = left
	}
	r.buf = r.buf[:want]
	got, err := r.readAt(r.buf, r.pos)
	if got < int(want) && err != nil {
		r.buf = r.buf[:0]
		return nil, errNotRead
	}
	r.bufAt = r.pos
	return r.buf[:min(n, got)], nil
}

// header reads an element's header at the position, and moves past it.
func (r *fileReader) header() (uint32, int64, error) {
	b, err := r.peek(12)
	if err != nil {
		return 0, 0, err
	}
	id, size, n, err := header(b)
	if err != nil {
		return 0, 0, err
	}
	r.pos += int64(n)
	return id, size, nil
}

// bytes reads n bytes, at most max, and never more than the file still
// holds: nothing is allocated for a size the file only claims.
func (r *fileReader) bytes(n, max int64) ([]byte, error) {
	if n < 0 || n > max || n > r.size-r.pos {
		return nil, errNotRead
	}
	b := make([]byte, n)
	if n <= 12 {
		p, err := r.peek(int(n))
		if err != nil || len(p) < int(n) {
			return nil, errNotRead
		}
		copy(b, p)
	} else if _, err := r.readAt(b, r.pos); err != nil {
		return nil, errNotRead
	}
	r.pos += n
	return b, nil
}

// elementAt reads the element at a position, which must be that one, of a
// known size within limit.
func (r *fileReader) elementAt(at int64, id uint32, limit int64) ([]byte, error) {
	if at < 0 || at > r.size {
		return nil, errNotRead
	}
	r.pos = at
	got, size, err := r.header()
	if err != nil || got != id || size < 0 || size > limit {
		return nil, errNotRead
	}
	return r.bytes(size, limit)
}
