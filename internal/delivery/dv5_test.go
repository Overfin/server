package delivery

import (
	"strings"
	"testing"

	"github.com/msfp-io/msfp-go/wire"
)

// Dolby Vision profile 5 carries no transfer tag: the plan tone maps it
// (wire's HighDynamicRange), and the arguments took it for SDR, a purple
// and green picture (seen on a real one, 2026-12-11). Now tone mapped: on
// the processor (Jellyfin's tonemapx applies its reshaping), on NVIDIA
// labelled PQ for tonemap_cuda, and never by Intel's VA-API, which
// handles HDR10 alone: decoded on the processor there.
func TestArgsDolbyVision5(t *testing.T) {
	dv5 := &wire.VideoStream{Codec: "hevc", Width: 3840, Height: 2160, BitDepth: 10, DV: &wire.VideoDV{Profile: 5, Level: 6}}
	tm := Order{Segments: SegmentsTS, Video: &VideoOrder{Codec: "h264", MaxHeight: 1080, MaxBitrate: 8_000_000, ToneMap: true}}
	j := job{Demuxer: "matroska", Order: tm, Video: dv5, Dir: "/d"}
	has(t, argsOf(t, j, Hardware{}), "-vf tonemapx=tonemap=bt2390:desat=0:peak=100:t=bt709:m=bt709:p=bt709:format=yuv420p,scale=w=-2:h=1080,format=yuv420p ")
	has(t, argsOf(t, j, nvidia), "-hwaccel cuda",
		"-vf setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc,tonemap_cuda=")
	got := argsOf(t, j, intel)
	has(t, got, "tonemapx=tonemap=bt2390", ",format=nv12,hwupload ")
	if strings.Contains(got, "-hwaccel") || strings.Contains(got, "tonemap_vaapi") {
		t.Errorf("VA-API: %s", got)
	}
}
