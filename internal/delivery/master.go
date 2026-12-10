package delivery

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/msfp-io/msfp-go/wire"
)

// Overfin writes the master playlist itself: one variant, MediaPlaylist,
// with what MSFP media section 3.1 and playback section 2.7 ask of it:
// BANDWIDTH, CODECS, RESOLUTION, VIDEO-RANGE, and SUPPLEMENTAL-CODECS when
// Dolby Vision is kept in fragmented MP4.

// MediaPlaylist is the media playlist's neutral name in the master.
const MediaPlaylist = "v0.m3u8"

// Master is the master playlist of a delivery made of copy c, its audio
// track audio, as ordered (o) and made (m).
func Master(c wire.Copy, audio string, o Order, m *Made) []byte {
	var attrs []string
	codecs, supplemental := masterCodecs(c, audio, o, m)
	attrs = append(attrs, "BANDWIDTH="+strconv.FormatInt(bandwidth(c, audio, o, m), 10))
	if codecs != "" {
		attrs = append(attrs, "CODECS="+strconv.Quote(codecs))
	}
	if w, h := resolution(c, o, m); w > 0 && h > 0 {
		attrs = append(attrs, fmt.Sprintf("RESOLUTION=%dx%d", w, h))
	}
	if o.Video != nil {
		attrs = append(attrs, "VIDEO-RANGE="+videoRange(c, o))
	}
	if supplemental != "" {
		attrs = append(attrs, "SUPPLEMENTAL-CODECS="+strconv.Quote(supplemental))
	}
	version := 3
	if o.Segments == SegmentsMP4 {
		version = 7
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:%d\n#EXT-X-INDEPENDENT-SEGMENTS\n", version)
	b.WriteString("#EXT-X-STREAM-INF:" + strings.Join(attrs, ",") + "\n" + MediaPlaylist + "\n")
	return []byte(b.String())
}

// masterCodecs are the CODECS of what is served, and the Dolby Vision
// entry kept in fragmented MP4 (SUPPLEMENTAL-CODECS, with its
// compatibility brand), if any.
func masterCodecs(c wire.Copy, audio string, o Order, m *Made) (codecs, supplemental string) {
	var list []string
	if v := o.Video; v != nil {
		if v.Copy && c.Video != nil {
			var base string
			base, supplemental = wire.CopiedVideoCodecs(*c.Video, o.Segments == SegmentsMP4)
			if base != "" {
				list = append(list, base)
			}
		} else if !v.Copy {
			height := v.MaxHeight
			if m != nil && m.Height > 0 {
				height = m.Height
			}
			width := 0
			if m != nil {
				width = m.Width
			}
			if width == 0 {
				width = height * 16 / 9
			}
			if s := madeVideoCodecs(v.Codec, width, height, framesPerSecond(c.Video)); s != "" {
				list = append(list, s)
			}
		}
	}
	if a := o.Audio; a != nil {
		s := ""
		if a.Copy {
			if t := track(c, audio); t != nil {
				s = t.Codecs
				if s == "" {
					s = madeAudioCodecs(t.Codec)
				}
			}
		} else {
			s = madeAudioCodecs(a.Codec)
		}
		if s != "" {
			list = append(list, s)
		}
	}
	return strings.Join(list, ","), supplemental
}

// madeVideoCodecs is a converted picture's codecs string, by its codec,
// size and frame rate (frames a second, 0 unknown: taken as 30): what
// FFmpegMaker's encoders write (8-bit, High or Main profile), at the
// lowest level whose limits on a picture's size and on samples a second
// take it, never below the one its height alone called for (720p60 and
// 1080p60 need a level more than at 30, and a player can refuse a stream
// above the level it was told).
func madeVideoCodecs(codec string, width, height int, fps float64) string {
	if fps <= 0 {
		fps = 30
	}
	byHeight := 2
	switch {
	case height <= 720:
		byHeight = 0
	case height <= 1080:
		byHeight = 1
	}
	pick := func(levels []videoLevel, floor int, size, rate float64) string {
		for i, l := range levels {
			if i >= floor && size <= l.size && rate <= l.rate {
				return l.codecs
			}
		}
		return levels[len(levels)-1].codecs
	}
	samples := float64(width * height)
	switch codec {
	case "h264":
		// Macroblocks: 16x16 pixels, a picture's rounded up.
		mbs := float64(((width + 15) / 16) * ((height + 15) / 16))
		return pick(h264Levels, []int{0, 2, 5}[byHeight], mbs, mbs*fps)
	case "hevc":
		return pick(hevcLevels, []int{0, 1, 4}[byHeight], samples, samples*fps)
	case "av1":
		return pick(av1Levels, []int{0, 1, 4}[byHeight], samples, samples*fps)
	}
	return ""
}

// framesPerSecond is a picture's frame rate, from its "<num>/<den>"; 0
// when it isn't known.
func framesPerSecond(v *wire.VideoStream) float64 {
	if v == nil {
		return 0
	}
	num, den, ok := strings.Cut(v.FPS, "/")
	n, err1 := strconv.ParseFloat(num, 64)
	d, err2 := strconv.ParseFloat(den, 64)
	if !ok || err1 != nil || err2 != nil || n <= 0 || d <= 0 {
		return 0
	}
	return n / d
}

// videoLevel is a level's limits: the largest picture (H.264: in
// macroblocks; HEVC and AV1: luma samples) and the most of them a second.
type videoLevel struct {
	codecs     string
	size, rate float64
}

// The levels a converted picture can be told at, lowest first (ITU-T
// H.264 table A-1, H.265 table A.8, AV1 annex A.3).
var (
	h264Levels = []videoLevel{
		{"avc1.64001f", 3600, 108000},   // 3.1
		{"avc1.640020", 5120, 216000},   // 3.2
		{"avc1.640028", 8192, 245760},   // 4
		{"avc1.64002a", 8704, 522240},   // 4.2
		{"avc1.640032", 22080, 589824},  // 5
		{"avc1.640033", 36864, 983040},  // 5.1, the floor above 1080
		{"avc1.640034", 36864, 2073600}, // 5.2
	}
	hevcLevels = []videoLevel{
		{"hvc1.1.6.L93.B0", 983040, 33177600},     // 3.1
		{"hvc1.1.6.L120.B0", 2228224, 66846720},   // 4
		{"hvc1.1.6.L123.B0", 2228224, 133693440},  // 4.1
		{"hvc1.1.6.L150.B0", 8912896, 267386880},  // 5
		{"hvc1.1.6.L153.B0", 8912896, 534773760},  // 5.1, the floor above 1080
		{"hvc1.1.6.L156.B0", 8912896, 1069547520}, // 5.2
	}
	av1Levels = []videoLevel{
		{"av01.0.05M.08", 1065024, 31950720},   // 3.1
		{"av01.0.08M.08", 2228224, 66846720},   // 4.0
		{"av01.0.09M.08", 2228224, 133693440},  // 4.1
		{"av01.0.12M.08", 8912896, 267386880},  // 5.0
		{"av01.0.13M.08", 8912896, 534773760},  // 5.1, the floor above 1080
		{"av01.0.14M.08", 8912896, 1069547520}, // 5.2
	}
)

// madeAudioCodecs is the codecs string of audio, by its codec: the fixed
// ones (wire.FixedAudioCodecs), and for AAC, MP3 and DTS those
// FFmpegMaker's encoders write (LC, layer 3, the core), for a copied track whose own
// isn't known too.
func madeAudioCodecs(codec string) string {
	if s := wire.FixedAudioCodecs(codec); s != "" {
		return s
	}
	return map[string]string{"aac": "mp4a.40.2", "mp3": "mp4a.40.34", "dts": "dtsc"}[codec]
}

// bandwidth is the peak bits a second of what is served: the copy's own
// rate for a stream copied, the cap made of one converted, with the
// audio's share.
func bandwidth(c wire.Copy, audio string, o Order, m *Made) int64 {
	var total int64
	fileRate := c.BitsPerSecond()
	videoCopied := o.Video != nil && o.Video.Copy
	if videoCopied || o.Video == nil && o.Audio != nil && o.Audio.Copy {
		total = fileRate
	}
	if v := o.Video; v != nil && !v.Copy {
		rate := v.MaxBitrate
		if m != nil && m.VideoBitrate > 0 {
			rate = min(rate, m.VideoBitrate)
		}
		total = int64(rate)
	}
	if a := o.Audio; a != nil && !a.Copy {
		total += int64(audioBitrate(a.Codec, a.Channels))
	} else if a != nil && !videoCopied && o.Video != nil {
		total += 640_000 // a copied track beside a converted picture
	}
	if total <= 0 {
		total = 1_000_000
	}
	return total
}

// resolution is the picture served: the copy's when copied, else what
// was made (the height asked, the copy's shape).
func resolution(c wire.Copy, o Order, m *Made) (int, int) {
	v := o.Video
	switch {
	case v == nil:
		return 0, 0
	case v.Copy && c.Video != nil:
		return c.Video.Width, c.Video.Height
	case v.Copy:
		return 0, 0
	case m != nil && m.Width > 0 && m.Height > 0:
		return m.Width, m.Height
	}
	h := v.MaxHeight
	if c.Video == nil || c.Video.Height <= 0 || c.Video.Width <= 0 {
		return 0, 0
	}
	h = min(h, c.Video.Height)
	w := int(float64(h)*float64(c.Video.Width)/float64(c.Video.Height)/2+0.5) * 2
	return w, h
}

// videoRange is the served picture's VIDEO-RANGE: the copy's own when its
// range is kept (wire.KeptVideoRange, Dolby Vision kept only when
// copied), else SDR.
func videoRange(c wire.Copy, o Order) string {
	v := o.Video
	kept := v.Copy || !v.ToneMap
	if !kept || c.Video == nil {
		return "SDR"
	}
	return wire.KeptVideoRange(*c.Video, v.Copy)
}
