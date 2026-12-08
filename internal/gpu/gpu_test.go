package gpu

import (
	"slices"
	"testing"

	"github.com/msfp-io/msfp-go/wire"
)

func TestFamilies(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range Families {
		if seen[f.ID] || f.ID == "" || f.Name == "" || f.Mode == "" {
			t.Errorf("family %+v", f)
		}
		seen[f.ID] = true
		for _, c := range append(f.Decodes, f.Encodes...) {
			if !slices.Contains([]Codec{H264, HEVC, HEVC10, VP9, VP910, AV1, MPEG2, VC1}, c) {
				t.Errorf("%s: unknown codec %q", f.ID, c)
			}
		}
	}
}

func TestKind(t *testing.T) {
	pq := wire.TransferPQ
	for _, c := range []struct {
		v    *wire.VideoStream
		want string
	}{
		{&wire.VideoStream{Codec: "h264"}, "H.264"},
		{&wire.VideoStream{Codec: "hevc", BitDepth: 10, Colour: &wire.VideoColour{Transfer: &pq}}, "HEVC 10-bit HDR"},
		{&wire.VideoStream{Codec: "av1", BitDepth: 10}, "AV1 10-bit"},
	} {
		if got := Kind(c.v); got != c.want {
			t.Errorf("Kind(%+v) = %q, want %q", c.v, got, c.want)
		}
	}
	if f, _ := Find("nvidia-pascal"); !f.Converts() {
		t.Error("pascal doesn't convert")
	}
	for _, id := range []string{"intel-arc", "amd-vcn4", Software} {
		if f, _ := Find(id); id != Software && !f.Converts() {
			t.Errorf("%s doesn't convert", id)
		}
	}
	if f, _ := Find("rockchip-rk3588"); f.Converts() {
		t.Error("rk3588 converts")
	}
}
