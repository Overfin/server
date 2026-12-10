package delivery

import (
	"testing"

	"github.com/msfp-io/msfp-go/wire"
)

// A converted picture's level counts its frame rate: 720p60 and 1080p60
// are a level above 30 (what x264 and x265 write, checked with ffprobe),
// never below what its height alone said.
func TestMadeVideoLevels(t *testing.T) {
	for _, tc := range []struct {
		codec         string
		width, height int
		fps           float64
		want          string
	}{
		{"h264", 1280, 720, 30, "avc1.64001f"},
		{"h264", 1280, 720, 60, "avc1.640020"},
		{"h264", 1920, 1080, 24000.0 / 1001, "avc1.640028"},
		{"h264", 1920, 1080, 60, "avc1.64002a"},
		{"h264", 3840, 2160, 24, "avc1.640033"},
		{"h264", 3840, 2160, 60, "avc1.640034"},
		{"h264", 1920, 1080, 0, "avc1.640028"}, // unknown: as 30
		{"hevc", 1280, 720, 60, "hvc1.1.6.L120.B0"},
		{"hevc", 1920, 1080, 30, "hvc1.1.6.L120.B0"},
		{"hevc", 1920, 1080, 60, "hvc1.1.6.L123.B0"},
		{"hevc", 3840, 2160, 30, "hvc1.1.6.L153.B0"}, // the floor above 1080
		{"av1", 1280, 720, 60, "av01.0.08M.08"},
		{"av1", 1920, 1080, 60, "av01.0.09M.08"},
		{"av1", 3840, 2160, 60, "av01.0.13M.08"},
	} {
		if got := madeVideoCodecs(tc.codec, tc.width, tc.height, tc.fps); got != tc.want {
			t.Errorf("%s %dx%d@%.3f: %s, want %s", tc.codec, tc.width, tc.height, tc.fps, got, tc.want)
		}
	}
	if f := framesPerSecond(&wire.VideoStream{FPS: "60000/1001"}); f < 59.9 || f > 60 {
		t.Errorf("60000/1001: %f", f)
	}
	for _, bad := range []string{"", "x", "30", "30/0", "-1/1"} {
		if f := framesPerSecond(&wire.VideoStream{FPS: bad}); f != 0 {
			t.Errorf("%q: %f", bad, f)
		}
	}
}
