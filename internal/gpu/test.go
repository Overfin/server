package gpu

import (
	"github.com/msfp-io/msfp-go/wire"
)

// Result is how one video converted.
type Result struct {
	Title string `json:"title"`
	Kind  string `json:"kind"` // "H.264", "HEVC 10-bit HDR"…
	OK    bool   `json:"ok"`
	// Speed is how much faster than real time it went.
	Speed float64 `json:"speed,omitempty"`
	// Reason is why it failed, from ffmpeg's errors.
	Reason string `json:"reason,omitempty"`
}

// Problem is what's wrong, in plain words for people to read.
type Problem string

func (p Problem) Error() string { return string(p) }

// Converts says whether Overfin's own ffmpeg converts video on family f:
// NVIDIA's GPUs and the processor (the transcoder plan: those first).
// The others make seek-bar previews only.
func (f Family) Converts() bool { return f.ID == Software || f.Mode == "nvenc" }

// Kind names a picture's format for people.
func Kind(v *wire.VideoStream) string {
	if v == nil {
		return ""
	}
	k, ok := map[string]string{"h264": "H.264", "hevc": "HEVC", "av1": "AV1", "vp9": "VP9"}[v.Codec]
	if !ok {
		k = v.Codec
	}
	if v.BitDepth >= 10 {
		k += " 10-bit"
	}
	if v.HighDynamicRange() {
		k += " HDR"
	}
	return k
}

// Round is x to a tenth.
func Round(x float64) float64 { return float64(int(x*10+0.5)) / 10 }
