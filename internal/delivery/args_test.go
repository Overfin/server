package delivery

import (
	"strconv"
	"strings"
	"testing"

	"github.com/msfp-io/msfp-go/wire"
)

func intp(n int) *int { return &n }

var (
	sdr1080 = &wire.VideoStream{Codec: "h264", Width: 1920, Height: 1080}
	hdr2160 = &wire.VideoStream{Codec: "hevc", Width: 3840, Height: 2160, BitDepth: 10,
		Colour: &wire.VideoColour{Primaries: intp(9), Transfer: intp(wire.TransferPQ), Matrix: intp(9)}}
	nvidia = Hardware{API: CUDA, Decodes: []string{"h264", "hevc", "hevc10"}}
	intel  = Hardware{API: VAAPI, Render: "/dev/dri/renderD128", ToneMaps: true, Decodes: []string{"h264", "hevc", "hevc10"}}
)

// On an Intel or AMD GPU, by VA-API: a picture of a codec it decodes is
// decoded, filtered and encoded there, HDR10 tone mapped by Intel's
// video processing; one tone mapped by the processor (HLG, or on AMD) or
// decoded there is uploaded to the GPU to be encoded.
func TestArgsVAAPI(t *testing.T) {
	o := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264", MaxHeight: 720, MaxBitrate: 3_605_960}}
	got := argsOf(t, job{Demuxer: "matroska", Order: o, Video: sdr1080, Dir: "/d"}, intel)
	has(t, got, "-init_hw_device vaapi=va:/dev/dri/renderD128 -filter_hw_device va -hwaccel vaapi -hwaccel_output_format vaapi -noautorotate -protocol_whitelist",
		"-codec:v:0 h264_vaapi -rc_mode VBR -b:v 3605960 -maxrate 3605960 -bufsize 7211920 -force_key_frames:0 expr:gte(t,n_forced*6)",
		"-vf setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709,scale_vaapi=w=-2:h=720:format=nv12 ")
	tm := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "hevc", MaxHeight: 2160, MaxBitrate: 9_203_848, ToneMap: true}}
	got = argsOf(t, job{Demuxer: "matroska", Order: tm, Video: hdr2160, Dir: "/d"}, intel)
	has(t, got, "-hwaccel vaapi", "-codec:v:0 hevc_vaapi",
		"-vf setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc,tonemap_vaapi=format=nv12:p=bt709:t=bt709:m=bt709 ")
	cpuToneMap := func(name string, v *wire.VideoStream, hw Hardware) {
		got := argsOf(t, job{Demuxer: "matroska", Order: tm, Video: v, Dir: "/d"}, hw)
		has(t, got, "-init_hw_device vaapi=va:/dev/dri/renderD128 -filter_hw_device va -protocol_whitelist", "-codec:v:0 hevc_vaapi",
			"tonemapx=tonemap=bt2390", ",format=nv12,hwupload ")
		if strings.Contains(got, "-hwaccel") || strings.Contains(got, "tonemap_vaapi") {
			t.Errorf("%s: %s", name, got)
		}
	}
	hlg := *hdr2160
	hlg.Colour = &wire.VideoColour{Primaries: intp(9), Transfer: intp(wire.TransferHLG), Matrix: intp(9)}
	cpuToneMap("HLG", &hlg, intel)
	amd := intel
	amd.ToneMaps = false
	cpuToneMap("AMD", hdr2160, amd)
	// HDR kept on AMD: decoded there.
	keep := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "hevc", MaxHeight: 1080, MaxBitrate: 4_000_000}}
	has(t, argsOf(t, job{Demuxer: "matroska", Order: keep, Video: hdr2160, Dir: "/d"}, amd), "-hwaccel vaapi", "scale_vaapi=w=-2:h=1080:format=nv12")
	// A copied picture uses no GPU.
	cp := Order{Segments: SegmentsTS, Video: &VideoOrder{Copy: true}}
	if got := argsOf(t, job{Demuxer: "matroska", Order: cp, Video: hdr2160, Dir: "/d"}, intel); strings.Contains(got, "vaapi") {
		t.Errorf("copied: %s", got)
	}
}

func argsOf(t *testing.T, j job, hw Hardware) string {
	t.Helper()
	a, err := ffmpegArgs(j, hw)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(a, " ")
}

func has(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("missing %q in\n%s", p, got)
		}
	}
}

// On an NVIDIA GPU, a picture of a codec it decodes is decoded, filtered
// and encoded there; a keyframe every 6 s of the file's time; an HDR
// picture tone mapped by CUDA.
func TestArgsNVIDIA(t *testing.T) {
	o := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264", MaxHeight: 720, MaxBitrate: 3_605_960},
		Audio: &AudioOrder{Index: 2, Codec: "aac", Channels: 2}}
	got := argsOf(t, job{Demuxer: "matroska", Order: o, Video: sdr1080, VideoIndex: 0, AudioChannels: 6, Dir: "/cache/d"}, nvidia)
	has(t, got, "-init_hw_device cuda=cu:0 -filter_hw_device cu -hwaccel cuda -hwaccel_output_format cuda",
		"-protocol_whitelist file -f matroska -i file:/proc/self/fd/3", "-map 0:0 -map 0:2 -map -0:s",
		"-codec:v:0 h264_nvenc -preset p1 -b:v 3605960 -maxrate 3605960 -bufsize 7211920",
		"-force_key_frames:0 expr:gte(t,n_forced*6)", "scale_cuda=w=-2:h=720:format=yuv420p",
		"-codec:a:0 libfdk_aac -ac 2 -ab 192000 -af volume=2", "-copyts -avoid_negative_ts disabled",
		"-f hls -max_delay 5000000 -hls_time 6 -hls_segment_type mpegts -start_number 0 -hls_segment_filename /cache/d/s%d.ts",
		"-hls_playlist_type vod")
	tm := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264", MaxHeight: 2160, MaxBitrate: 9_203_848, ToneMap: true}}
	has(t, argsOf(t, job{Demuxer: "matroska", Order: tm, Video: hdr2160, Dir: "/d"}, nvidia),
		"tonemap_cuda=format=yuv420p:p=bt709:t=bt709:m=bt709:tonemap=bt2390:peak=100:desat=0")
	hevc := Order{Segments: SegmentsMP4, Video: &VideoOrder{Codec: "hevc", MaxHeight: 1080, MaxBitrate: 4_000_000}}
	has(t, argsOf(t, job{Demuxer: "matroska", Order: hevc, Video: sdr1080, Dir: "/d"}, nvidia), "-codec:v:0 hevc_nvenc", "-tag:v:0 hvc1")
	// A codec the GPU doesn't decode: the processor decodes and filters,
	// NVENC encodes.
	av1 := &wire.VideoStream{Codec: "av1", Width: 1920, Height: 1080}
	got = argsOf(t, job{Demuxer: "matroska", Order: o, Video: av1, Dir: "/d"}, nvidia)
	if strings.Contains(got, "-hwaccel") || !strings.Contains(got, "h264_nvenc") || !strings.Contains(got, "scale=w=-2:h=720,format=yuv420p") {
		t.Errorf("CPU decode, NVENC encode: %s", got)
	}
}

// On the processor: x264 at a capped rate, tone mapping by tonemapx; a
// restart after a seek starts at its segment and time, copied audio
// before it dropped; MP4 segments with their init segment.
func TestArgsCPU(t *testing.T) {
	o := Order{Segments: SegmentsMP4, Video: &VideoOrder{Codec: "h264", MaxHeight: 1080, MaxBitrate: 8_000_000, ToneMap: true},
		Audio: &AudioOrder{Index: 1, Copy: true}}
	got := argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, Dir: "/d", StartSegment: 66, StartSeconds: 396}, Hardware{})
	has(t, got, "-ss 396.000 -protocol_whitelist file -f matroska -i file:/proc/self/fd/3", "-codec:v:0 libx264 -preset veryfast -crf 23 -maxrate 8000000 -bufsize 16000000",
		"tonemapx=tonemap=bt2390", "scale=w=-2:h=1080,format=yuv420p", "-codec:a:0 copy -bsf:a noise=drop='lt(pts*tb\\,396.000)'",
		"-copyts -avoid_negative_ts make_non_negative",
		"-hls_segment_type fmp4 -hls_segment_options movflags=+frag_discont -hls_fmp4_init_filename init.mp4 -start_number 66 -hls_segment_filename /d/s%d.mp4")
	if strings.Contains(got, "hwaccel") || strings.Contains(got, "volume") || strings.Contains(got, "noaccurate_seek") {
		t.Errorf("CPU: %s", got)
	}
}

// A copied picture in MP4 segments is sought even from 0, and after a
// seek what's before the start is dropped, its audio's and its own, in
// TS segments too.
func TestArgsCopiedStart(t *testing.T) {
	o := Order{Segments: SegmentsMP4, Video: &VideoOrder{Copy: true}, Audio: &AudioOrder{Index: 1, Copy: true}}
	got := argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, Dir: "/d"}, nvidia)
	has(t, got, "-probesize 1G -ss 0.000 -noaccurate_seek -protocol_whitelist", "-bsf:v:0 hevc_metadata -codec:a:0 copy -copyts")
	got = argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, Dir: "/d", StartSegment: 50, StartSeconds: 100.1, SeekSeconds: 101.101}, nvidia)
	has(t, got, "-bsf:v:0 hevc_metadata,noise=drop='lt(pts*tb\\,100.096)' -codec:a:0 copy -bsf:a noise=drop='lt(pts*tb\\,100.100)' -copyts")
	if strings.Contains(got, "genpts") {
		t.Errorf("Matroska: %s", got)
	}
	// AVI keeps no picture's time: ffmpeg makes them up.
	if got := argsOf(t, job{Demuxer: "avi", Order: o, Video: hdr2160, Dir: "/d"}, nvidia); !strings.Contains(got, "-probesize 1G -fflags +genpts -protocol_whitelist file -f avi ") {
		t.Errorf("AVI: %s", got)
	}
	o.Segments = SegmentsTS
	got = argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, Dir: "/d", StartSegment: 50, StartSeconds: 100.1, SeekSeconds: 101.101}, nvidia)
	has(t, got, "-codec:a:0 copy -bsf:a noise=drop='lt(pts*tb\\,100.100)' -copyts")
	has(t, got, "-codec:v:0 copy -bsf:v:0 noise=drop='lt(pts*tb\\,100.096)' -codec:a:0")
	got = argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, Dir: "/d"}, nvidia)
	if strings.Contains(got, "-ss ") || strings.Contains(got, "-bsf") {
		t.Errorf("TS from 0: %s", got)
	}
}

// A copied picture restarted after a seek: its audio, converted, from the
// keyframe the picture starts at (not the time asked, past it), what's
// before the start dropped, louder if made stereo.
func TestArgsCopyRestart(t *testing.T) {
	o := Order{Segments: SegmentsMP4, Video: &VideoOrder{Copy: true}, Audio: &AudioOrder{Index: 1, Codec: "aac", Channels: 2}}
	got := argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, AudioChannels: 6, Dir: "/d",
		StartSegment: 154, StartSeconds: 308.308, SeekSeconds: 309.309}, nvidia)
	has(t, got, "-ss 309.309 -noaccurate_seek ", "-codec:a:0 libfdk_aac -ac 2 -ab 192000 -af atrim=start=308.308,volume=2",
		"movflags=+frag_discont")
	o.Segments = SegmentsTS
	if got := argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, AudioChannels: 2, Dir: "/d",
		StartSegment: 154, StartSeconds: 308.308, SeekSeconds: 309.309}, nvidia); !strings.Contains(got, "-af atrim=start=308.308 ") ||
		!strings.Contains(got, "-avoid_negative_ts disabled") || strings.Contains(got, "frag_discont") {
		t.Errorf("TS restart: %s", got)
	}
}

// A copied picture is copied (HEVC tagged for MP4 segments); audio kept
// stereo isn't made louder; what Overfin's ffmpeg doesn't make is refused.
func TestArgsCopyAndRefusals(t *testing.T) {
	o := Order{Segments: SegmentsMP4, Video: &VideoOrder{Copy: true}, Audio: &AudioOrder{Index: 1, Codec: "aac", Channels: 2}}
	got := argsOf(t, job{Demuxer: "matroska", Order: o, Video: hdr2160, AudioChannels: 2, Dir: "/d"}, nvidia)
	has(t, got, "-codec:v:0 copy -tag:v:0 hvc1 -bsf:v:0 hevc_metadata", "-hls_time 0.001 ")
	ts := o
	ts.Segments = SegmentsTS
	if got := argsOf(t, job{Demuxer: "matroska", Order: ts, Video: hdr2160, AudioChannels: 2, Dir: "/d"}, nvidia); strings.Contains(got, "hevc_metadata") {
		t.Errorf("TS copy: %s", got)
	}
	if strings.Contains(got, "volume") || strings.Contains(got, "hwaccel") {
		t.Errorf("copy: %s", got)
	}
	for _, bad := range []Order{
		{Segments: SegmentsTS},
		{Segments: "dash", Video: &VideoOrder{Copy: true}},
		{Segments: SegmentsTS, Video: &VideoOrder{Codec: "vp9", MaxBitrate: 1}},
		{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264"}},
		{Segments: SegmentsTS, Audio: &AudioOrder{Codec: "dts", Channels: 2}},
	} {
		if _, err := ffmpegArgs(job{Demuxer: "matroska", Order: bad, Video: sdr1080, Dir: "/d"}, Hardware{}); err == nil {
			t.Errorf("made: %+v", bad)
		}
	}
}

// A converted picture's size: the copy's, capped by the order's height,
// the shape kept, even.
func TestOutSize(t *testing.T) {
	v := &wire.VideoStream{Width: 1920, Height: 1080}
	for _, c := range []struct{ max, w, h int }{{720, 1280, 720}, {2160, 1920, 1080}, {0, 1920, 1080}, {481, 852, 480}} {
		h := outHeight(&VideoOrder{MaxHeight: c.max}, v)
		if w := outWidth(v, h); w != c.w || h != c.h {
			t.Errorf("cap %d: %dx%d, want %dx%d", c.max, w, h, c.w, c.h)
		}
	}
}

// A converted picture is labelled with the colours it has: HDR's own
// transfer for the GPU's tone mapping (HLG isn't PQ), BT.601 for SD (by
// its matrix, or untagged), BT.709 for the rest.
func TestArgsColours(t *testing.T) {
	hlg := &wire.VideoStream{Codec: "hevc", Width: 3840, Height: 2160, BitDepth: 10,
		Colour: &wire.VideoColour{Primaries: intp(9), Transfer: intp(wire.TransferHLG), Matrix: intp(9)}}
	tm := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264", MaxHeight: 1080, MaxBitrate: 8_000_000, ToneMap: true}}
	has(t, argsOf(t, job{Demuxer: "matroska", Order: tm, Video: hlg, Dir: "/d"}, nvidia),
		"setparams=color_primaries=bt2020:color_trc=arib-std-b67:colorspace=bt2020nc,tonemap_cuda")
	has(t, argsOf(t, job{Demuxer: "matroska", Order: tm, Video: hdr2160, Dir: "/d"}, nvidia),
		"setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc,tonemap_cuda")
	o := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264", MaxHeight: 1080, MaxBitrate: 4_000_000}}
	pal := &wire.VideoStream{Codec: "mpeg2video", Width: 720, Height: 576,
		Colour: &wire.VideoColour{Primaries: intp(5), Matrix: intp(5)}}
	untagged := &wire.VideoStream{Codec: "h264", Width: 720, Height: 480}
	for _, c := range []struct {
		v    *wire.VideoStream
		want string
	}{
		{pal, "setparams=color_primaries=bt470bg:color_trc=smpte170m:colorspace=bt470bg"},
		{untagged, "setparams=color_primaries=smpte170m:color_trc=smpte170m:colorspace=smpte170m"},
		{sdr1080, "setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709"},
	} {
		for _, hw := range []Hardware{{}, nvidia} {
			has(t, argsOf(t, job{Demuxer: "matroska", Order: o, Video: c.v, Dir: "/d"}, hw), c.want)
		}
	}
}

// Converted audio is counted at the rate it's made at: in the cap's
// share and the master playlist's BANDWIDTH as in ffmpeg's -ab (5.1 AC-3
// at 640 kb/s, not 384).
func TestAudioRateCounted(t *testing.T) {
	for _, c := range []struct {
		codec    string
		channels int
		want     int
	}{{"aac", 2, 192_000}, {"aac", 6, 384_000}, {"ac3", 6, 640_000}, {"eac3", 6, 640_000}, {"ac3", 2, 192_000}} {
		a := &AudioOrder{Index: 1, Codec: c.codec, Channels: c.channels}
		args, err := audioArgs(a, 6)
		if err != nil || !strings.Contains(strings.Join(args, " "), "-ab "+strconv.Itoa(c.want)) {
			t.Errorf("%s %d: %v %v", c.codec, c.channels, args, err)
		}
		if got := audioKbps(a); got != c.want/1000 {
			t.Errorf("%s %d: the cap leaves %d kb/s", c.codec, c.channels, got)
		}
		o := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264", MaxHeight: 1080, MaxBitrate: 4_000_000}, Audio: a}
		if got := bandwidth(wire.Copy{}, "", o, nil); got != int64(4_000_000+c.want) {
			t.Errorf("%s %d: BANDWIDTH %d", c.codec, c.channels, got)
		}
	}
	if audioKbps(nil) != 0 || audioKbps(&AudioOrder{Copy: true}) != 640 {
		t.Error("no audio, or copied")
	}
}
