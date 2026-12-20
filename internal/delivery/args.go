package delivery

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/msfp-io/msfp-go/wire"
)

// SegmentSeconds is how long a converted picture's segments are: a
// keyframe is forced every SegmentSeconds of the file's own time, so a
// restart (a seek) cuts where the first run would have.
const SegmentSeconds = 6

// The GPU APIs Overfin's ffmpeg converts video with.
const (
	CUDA  = "cuda"  // NVIDIA: CUDA decoding and filters, NVENC encoding
	VAAPI = "vaapi" // Intel and AMD: VA-API decoding, filters and encoding
)

// Hardware is where Overfin's ffmpeg converts video: on a GPU (decoding
// there where it decodes the codec), else on the processor (API "").
type Hardware struct {
	API string
	// Device is the CUDA device's index.
	Device int
	// Render is VA-API's render device (/dev/dri/renderD…).
	Render string
	// ToneMaps says the VA-API GPU tone maps HDR10 (Intel's video
	// processing; AMD's driver has none): else an HDR picture to tone map
	// is decoded and tone mapped on the processor, encoded on the GPU.
	ToneMaps bool
	// Decodes and Encodes are the codecs (registry tokens) the GPU
	// decodes and encodes.
	Decodes, Encodes []string
}

// decodes says whether the GPU decodes a picture: its codec, and deeper
// than 8 bits, its 10-bit decoder ("hevc10", "vp910"; "h26410", which no
// GPU has: NVDEC and Intel's don't decode 10-bit H.264, Hi10P).
// A rotated picture is decoded on the processor, which turns it (on the
// GPU, -noautorotate: it came out sideways, its size wrong).
func (h Hardware) decodes(v *wire.VideoStream) bool {
	if h.API == "" || v == nil {
		return false
	}
	if r := v.Rotation; r != nil && *r != 0 {
		return false
	}
	codec := v.Codec
	if v.BitDepth > 8 && (codec == "hevc" || codec == "vp9" || codec == "h264") {
		codec += "10"
	}
	return slices.Contains(h.Decodes, codec)
}

// job is one run of ffmpeg for an order: the demuxer of the copy's file
// (which ffmpeg gets as its descriptor 3, opened and checked by Overfin,
// never a path), the copy's video facts, the ffprobe indexes of the
// streams kept, the output folder, and the first segment it writes (a
// restart after a seek starts further on).
type job struct {
	Demuxer    string
	Order      Order
	Video      *wire.VideoStream
	VideoIndex int
	// AudioChannels are the kept audio stream's own channels (0: not
	// known).
	AudioChannels int
	Dir           string
	StartSegment  int
	// StartSeconds is where the run's segment starts; SeekSeconds, where
	// ffmpeg is asked to seek, when that's elsewhere (a copied picture:
	// past the keyframe, which ffmpeg's seek would land before).
	StartSeconds float64
	SeekSeconds  float64
	// Parts is how many files the input is: a stacked film's, more than
	// one (input).
	Parts int
	// Offset is the file's own time at the film's start (a Matroska
	// file's first keyframe, when its times don't start at 0): ffmpeg
	// keeps the file's times (-copyts), so a time compared to its packets'
	// or frames' adds it. Its -ss counts from the start already.
	Offset float64
}

// errArgs is an order Overfin's ffmpeg doesn't make.
var errArgs = errors.New("delivery: not made by Overfin's ffmpeg")

// shown is a picture's size as it's shown: turned a quarter (a phone's
// video), its width and height swap. ffmpeg turns it as it decodes on the
// processor, before any filter; rotated, it's never decoded on the GPU
// (Hardware.decodes).
func shown(v *wire.VideoStream) (w, h int) {
	if v == nil {
		return 0, 0
	}
	if r := v.Rotation; r != nil && (*r == 90 || *r == 270) {
		return v.Height, v.Width
	}
	return v.Width, v.Height
}

// outHeight is the height a converted picture is made at: the copy's as
// shown, capped by the order's (even).
func outHeight(o *VideoOrder, v *wire.VideoStream) int {
	_, h := shown(v)
	if o.MaxHeight > 0 && (h == 0 || o.MaxHeight < h) {
		h = o.MaxHeight
	}
	return h &^ 1
}

// outWidth is the width of a picture made at height h, the copy's shape
// as shown kept (even).
func outWidth(v *wire.VideoStream, h int) int {
	sw, sh := shown(v)
	if sh == 0 || sw == 0 {
		return 0
	}
	if h >= sh {
		return sw &^ 1
	}
	return (sw * h / sh) &^ 1
}

// hdr says whether the copy's picture is HDR (PQ, HLG or Dolby Vision).
func hdr(v *wire.VideoStream) bool {
	// As the plan judges it (wire's HighDynamicRange): Dolby Vision too,
	// whose profile 5 carries no transfer tag. Taken for SDR, its picture
	// came out purple and green.
	return v != nil && v.HighDynamicRange()
}

// ffmpegArgs are ffmpeg's arguments for a job, on hw: closed values only,
// besides the output folder's path, which Overfin gives. The input is the
// file Overfin opened (descriptor 3), read as its sniffed type only, with
// the file protocol only: a file that is really a playlist or a concat
// list can't make ffmpeg open anything else (rule 142). A stacked film's
// parts are read through a concat list Overfin writes (input).
func ffmpegArgs(j job, hw Hardware) ([]string, error) {
	o := j.Order
	if o.Video == nil && o.Audio == nil || j.Demuxer == "" {
		return nil, errArgs
	}
	convert := o.Video != nil && !o.Video.Copy
	if convert && j.Video == nil {
		return nil, errArgs
	}
	gpuDecode := convert && hw.decodes(j.Video)
	if gpuDecode && hw.API == VAAPI && o.Video.ToneMap && hdr(j.Video) && (!hw.ToneMaps || !pq(j.Video)) {
		// VA-API tone maps HDR10 on Intel only: anything else is tone
		// mapped by the processor, so decoded there.
		gpuDecode = false
	}
	a := []string{"-hide_banner", "-nostdin", "-loglevel", "warning", "-analyzeduration", "200M", "-probesize", "1G"}
	copyMKV := o.Video != nil && o.Video.Copy && o.Segments == SegmentsMP4 && j.Demuxer == "matroska"
	if seek := max(j.SeekSeconds, j.StartSeconds); seek > 0 || copyMKV {
		// A copied Matroska picture in MP4 segments is sought even from 0:
		// read from the file's start, ffmpeg gives the keyframe its own
		// time as DTS, with no room for the B-frames after it (some files
		// then had every frame bumped a tick apart); sought, it gives the
		// room. Not AVI: sought to 0, ffmpeg can't, and starts at the next
		// keyframe.
		a = append(a, "-ss", strconv.FormatFloat(seek, 'f', 3, 64))
		if o.Video != nil && o.Video.Copy {
			// From the keyframe the copied picture starts at, audio too:
			// a converted one began at the time asked, past it (half a
			// keyframe gap, a second of no sound after each seek).
			a = append(a, "-noaccurate_seek")
		}
	}
	switch {
	case gpuDecode && hw.API == CUDA:
		a = append(a, "-init_hw_device", "cuda=cu:"+strconv.Itoa(hw.Device), "-filter_hw_device", "cu",
			"-hwaccel", "cuda", "-hwaccel_output_format", "cuda", "-noautorotate", "-hwaccel_flags", "+unsafe_output", "-threads", "1")
	case convert && hw.API == VAAPI:
		// The device for the encoder too: a picture decoded on the
		// processor is uploaded to it.
		a = append(a, "-init_hw_device", "vaapi=va:"+hw.Render, "-filter_hw_device", "va")
		if gpuDecode {
			a = append(a, "-hwaccel", "vaapi", "-hwaccel_output_format", "vaapi", "-noautorotate")
		}
	}
	if j.Demuxer == "avi" && o.Video != nil && o.Video.Copy {
		// AVI keeps no picture's time but its place: ffmpeg gives a
		// copied one none, and the segments came out with no picture.
		// The times it makes up are the decode times shifted: right only
		// for pictures shown in decode order, the only H.264 AVIs remuxed
		// (subtitles.Keyframes reads no keyframes from the others).
		a = append(a, "-fflags", "+genpts")
	}
	if j.Parts > 1 {
		// A stacked film's parts, listed in descriptor 3 (input).
		a = append(a, "-protocol_whitelist", "file", "-format_whitelist", "concat,"+j.Demuxer, "-f", "concat", "-safe", "0")
	} else {
		a = append(a, "-protocol_whitelist", "file", "-f", j.Demuxer)
	}
	a = append(a, "-i", "file:/proc/self/fd/3", "-map_metadata", "-1", "-map_chapters", "-1", "-threads", "0")
	if o.Video != nil {
		a = append(a, "-map", "0:"+strconv.Itoa(j.VideoIndex))
	}
	if o.Audio != nil {
		a = append(a, "-map", "0:"+strconv.Itoa(o.Audio.Index))
	}
	a = append(a, "-map", "-0:s")
	if v := o.Video; v != nil {
		if v.Copy {
			a = append(a, "-codec:v:0", "copy")
			var bsf []string
			if o.Segments == SegmentsMP4 && j.Video != nil && j.Video.Codec == "hevc" {
				// hvc1 needs the parameter sets in the MP4 header; some
				// Matroska files keep them only in the stream, and without
				// this filter the header has none and no player decodes it.
				// A file that has them comes out the same.
				a = append(a, "-tag:v:0", "hvc1")
				bsf = append(bsf, "hevc_metadata")
			}
			if j.StartSeconds > 0 {
				// An open GOP's keyframe is followed by pictures shown
				// before it, which need the GOP before to decode. After a
				// seek they are dropped: kept, in MP4 segments their times
				// fell under the keyframe's DTS and the muxer bumped them
				// a tick apart, and TS segments started before their
				// keyframe. Half a frame of 120 fps under the keyframe,
				// for rounding.
				bsf = append(bsf, fmt.Sprintf("noise=drop='lt(pts*tb\\,%.3f)'", j.StartSeconds-0.004))
			}
			if len(bsf) > 0 {
				a = append(a, "-bsf:v:0", strings.Join(bsf, ","))
			}
		} else {
			va, err := videoArgs(j, hw, gpuDecode)
			if err != nil {
				return nil, err
			}
			a = append(a, va...)
			if o.Segments == SegmentsMP4 && v.Codec == "hevc" {
				// As Apple's players read HEVC in MP4 (checked on a
				// Tesla P40: NVENC writes hev1 otherwise).
				a = append(a, "-tag:v:0", "hvc1")
			}
		}
	}
	if au := o.Audio; au != nil {
		if au.Copy {
			a = append(a, "-codec:a:0", "copy")
			if j.StartSeconds > 0 {
				// The audio before the start, which the picture's keyframe
				// brought in, is dropped.
				a = append(a, "-bsf:a", fmt.Sprintf("noise=drop='lt(pts*tb\\,%.3f)'", j.StartSeconds+j.Offset))
			}
		} else {
			aa, err := audioArgs(au, j.AudioChannels)
			if err != nil {
				return nil, err
			}
			if o.Video != nil && o.Video.Copy && j.StartSeconds > 0 {
				// The audio before the start, which the picture's keyframe
				// brought in, is dropped.
				trim := fmt.Sprintf("atrim=start=%.3f", j.StartSeconds+j.Offset)
				if i := slices.Index(aa, "-af"); i >= 0 {
					aa[i+1] = trim + "," + aa[i+1]
				} else {
					aa = append(aa, "-af", trim)
				}
			}
			a = append(a, aa...)
		}
	}
	// A converted picture is cut every SegmentSeconds (its keyframes
	// forced there); a copied one at every keyframe it has, whatever the
	// run's start, so a restart cuts where the first run did. ffmpeg cuts
	// once the run's average reaches hls_time: at 0.1 s, a keyframe less
	// than that after the run's first got no segment of its own, and every
	// later one held the playlist's next.
	step := strconv.Itoa(SegmentSeconds)
	if o.Video != nil && o.Video.Copy {
		step = "0.001"
	}
	// MP4 segments carry the run's own times (frag_discont below), which
	// an MP4 fragment can't have below zero: a run from the start, its
	// audio encoder's priming and its first B-frames just under, is moved
	// up that little (the picture and the sound alike).
	avoid := "disabled"
	if o.Segments == SegmentsMP4 {
		avoid = "make_non_negative"
	}
	a = append(a, "-copyts", "-avoid_negative_ts", avoid, "-max_muxing_queue_size", "2048",
		"-f", "hls", "-max_delay", "5000000", "-hls_time", step)
	switch o.Segments {
	case SegmentsTS:
		a = append(a, "-hls_segment_type", "mpegts", "-start_number", strconv.Itoa(j.StartSegment),
			"-hls_segment_filename", j.Dir+"/s%d.ts")
	case SegmentsMP4:
		// Each segment's times are the file's (frag_discont): without it,
		// a run restarted by a seek counted from zero again, and the
		// player, which reads the first run's init segment only, put its
		// segments back at the start (picture stalled, position jumping,
		// sound repeated).
		a = append(a, "-hls_segment_type", "fmp4", "-hls_segment_options", "movflags=+frag_discont", "-hls_fmp4_init_filename", "init.mp4",
			"-start_number", strconv.Itoa(j.StartSegment), "-hls_segment_filename", j.Dir+"/s%d.mp4")
	default:
		return nil, errArgs
	}
	return append(a, "-hls_playlist_type", "vod", "-hls_list_size", "0", "-y", j.Dir+"/ffmpeg.m3u8"), nil
}

// videoArgs are a converted picture's arguments: the encoder, its rate,
// a keyframe every SegmentSeconds of the file's time, and the filters
// (tone mapping, the size).
func videoArgs(j job, hw Hardware, gpuDecode bool) ([]string, error) {
	v := j.Order.Video
	if v.MaxBitrate <= 0 {
		return nil, errArgs
	}
	rate := strconv.Itoa(v.MaxBitrate)
	buf := strconv.Itoa(v.MaxBitrate * 2)
	keys := []string{"-force_key_frames:0", "expr:gte(t,n_forced*" + strconv.Itoa(SegmentSeconds) + ")"}
	var a []string
	switch hw.API {
	case CUDA:
		enc := map[string]string{"h264": "h264_nvenc", "hevc": "hevc_nvenc", "av1": "av1_nvenc"}[v.Codec]
		if enc == "" {
			return nil, errArgs
		}
		a = append(a, "-codec:v:0", enc, "-preset", "p1", "-b:v", rate, "-maxrate", rate, "-bufsize", buf, "-forced-idr", "1")
	case VAAPI:
		enc := map[string]string{"h264": "h264_vaapi", "hevc": "hevc_vaapi", "av1": "av1_vaapi"}[v.Codec]
		if enc == "" {
			return nil, errArgs
		}
		// A frame forced to a keyframe is an IDR frame to VA-API's
		// encoders.
		a = append(a, "-codec:v:0", enc, "-rc_mode", "VBR", "-b:v", rate, "-maxrate", rate, "-bufsize", buf)
	default:
		switch v.Codec {
		case "h264":
			a = append(a, "-codec:v:0", softwareVideoEncoders["h264"], "-preset", "veryfast", "-crf", "23", "-maxrate", rate, "-bufsize", buf,
				"-sc_threshold:v:0", "0")
		case "hevc":
			a = append(a, "-codec:v:0", softwareVideoEncoders["hevc"], "-preset", "veryfast", "-crf", "28", "-maxrate", rate, "-bufsize", buf,
				"-x265-params", "scenecut=0:open-gop=0")
		case "av1":
			a = append(a, "-codec:v:0", softwareVideoEncoders["av1"], "-preset", "10", "-crf", "35",
				"-svtav1-params", "mbr="+strconv.Itoa(v.MaxBitrate/1000))
		default:
			return nil, errArgs
		}
	}
	a = append(a, keys...)
	h := outHeight(v, j.Video)
	_, shownHeight := shown(j.Video)
	scaled := h > 0 && h < shownHeight
	toneMap := v.ToneMap && hdr(j.Video)
	var f []string
	switch {
	case gpuDecode && hw.API == VAAPI:
		if toneMap {
			f = append(f, hdrParams(j.Video), "tonemap_vaapi=format=nv12:p=bt709:t=bt709:m=bt709")
		} else {
			f = append(f, sdrParams(j.Video))
		}
		if scaled {
			f = append(f, "scale_vaapi=w=-2:h="+strconv.Itoa(h)+":format=nv12")
		} else if !toneMap {
			f = append(f, "scale_vaapi=format=nv12")
		}
	case gpuDecode:
		if toneMap {
			f = append(f, hdrParams(j.Video),
				"tonemap_cuda=format=yuv420p:p=bt709:t=bt709:m=bt709:tonemap=bt2390:peak=100:desat=0")
		} else {
			f = append(f, sdrParams(j.Video))
		}
		if scaled {
			f = append(f, "scale_cuda=w=-2:h="+strconv.Itoa(h)+":format=yuv420p")
		} else if !toneMap {
			f = append(f, "scale_cuda=format=yuv420p")
		}
	default:
		if toneMap {
			f = append(f, "tonemapx=tonemap=bt2390:desat=0:peak=100:t=bt709:m=bt709:p=bt709:format=yuv420p")
		} else {
			f = append(f, sdrParams(j.Video))
		}
		if scaled {
			f = append(f, "scale=w=-2:h="+strconv.Itoa(h))
		}
		if hw.API == VAAPI {
			f = append(f, "format=nv12", "hwupload")
		} else {
			f = append(f, "format=yuv420p")
		}
	}
	return append(a, "-vf", strings.Join(f, ",")), nil
}

// pq says a picture is HDR10's (PQ), the HDR VA-API tone maps.
func pq(v *wire.VideoStream) bool {
	return v != nil && v.Colour != nil && v.Colour.Transfer != nil && *v.Colour.Transfer == wire.TransferPQ
}

// hdrParams labels an HDR picture for the GPU's tone mapping: BT.2020,
// with its own transfer, PQ or HLG (HLG read as PQ came out too dark or
// too bright).
func hdrParams(v *wire.VideoStream) string {
	trc := "smpte2084"
	if v != nil && v.Colour != nil && v.Colour.Transfer != nil && *v.Colour.Transfer == wire.TransferHLG {
		trc = "arib-std-b67"
	}
	return "setparams=color_primaries=bt2020:color_trc=" + trc + ":colorspace=bt2020nc"
}

// sdrParams labels a converted SDR picture with the colours it has, as
// it's not converted to others: BT.601 (PAL's or NTSC's) when the copy's
// matrix says so, or, untagged, when it's SD (as players take an untagged
// SD picture); else BT.709. Labelled BT.709, a BT.601 picture's reds and
// greens came out a little off.
func sdrParams(v *wire.VideoStream) string {
	const bt470bg, smpte170m = 5, 6 // H.273's matrix and primaries code points
	var matrix, primaries int
	if v != nil && v.Colour != nil {
		if v.Colour.Matrix != nil {
			matrix = *v.Colour.Matrix
		}
		if v.Colour.Primaries != nil {
			primaries = *v.Colour.Primaries
		}
	}
	sd := matrix == bt470bg || matrix == smpte170m || matrix == 0 && v != nil && v.Height > 0 && v.Height < 720
	if !sd {
		return "setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709"
	}
	prim, space := "smpte170m", "smpte170m"
	if primaries == bt470bg {
		prim = "bt470bg"
	}
	if matrix == bt470bg {
		space = "bt470bg"
	}
	return "setparams=color_primaries=" + prim + ":color_trc=smpte170m:colorspace=" + space
}

// softwareVideoEncoders are the encoders of the video codecs Overfin's
// ffmpeg converts to on the processor.
var softwareVideoEncoders = map[string]string{"h264": "libx264", "hevc": "libx265", "av1": "libsvtav1"}

// audioEncoders are the encoders of the audio codecs Overfin's ffmpeg
// converts to (registry tokens).
var audioEncoders = map[string]string{"aac": "libfdk_aac", "ac3": "ac3", "eac3": "eac3", "mp3": "libmp3lame", "opus": "libopus", "flac": "flac"}

// encoderChannels is the most channels, up to n, codec's encoder takes:
// ffmpeg gives -ac its default layout, which some refuse (AC-3 and E-AC-3
// past 5.1, MP3 past stereo, Opus at 2.1 and 4.0), failing every segment.
func encoderChannels(codec string, n int) int {
	switch codec {
	case "ac3", "eac3":
		return min(n, 6)
	case "mp3":
		return min(n, 2)
	case "opus":
		if n == 3 || n == 4 {
			return 2
		}
	}
	return n
}

// audioBitrate is a converted audio stream's rate, bits a second: the
// one audioArgs asks; FLAC, lossless, is asked none, and takes at most
// what uncompressed 16-bit 48 kHz sound does.
func audioBitrate(codec string, channels int) int {
	switch {
	case codec == "flac":
		return channels * 768_000
	case channels <= 2:
		return 192_000
	case codec == "ac3" || codec == "eac3":
		return 640_000
	}
	return 384_000
}

// audioArgs are a converted audio stream's arguments: the encoder, its
// channels and rate; a stream of more channels brought down to stereo is
// made louder.
func audioArgs(au *AudioOrder, from int) ([]string, error) {
	enc := audioEncoders[au.Codec]
	if enc == "" || au.Channels <= 0 {
		return nil, errArgs
	}
	a := []string{"-codec:a:0", enc, "-ac", strconv.Itoa(au.Channels)}
	if au.Codec != "flac" {
		a = append(a, "-ab", strconv.Itoa(audioBitrate(au.Codec, au.Channels)))
	}
	if au.Channels <= 2 && from > 2 {
		a = append(a, "-af", "volume=2")
	}
	return a, nil
}
