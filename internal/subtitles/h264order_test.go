package subtitles

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// Two SPSs of AVI files on a NAS: x264's High profile with B-frames
// (max_num_reorder_frames 2, an emulation prevention byte in it), and a
// Main profile one without (0).
var (
	spsReordering, _    = hex.DecodeString("67640016acd940b43db0110000030001000003001e8f162d96")
	spsNotReordering, _ = hex.DecodeString("674d40339a7405a08bf7808800001f480007530478c195")
)

// bitWriter writes an SPS's fields, for the cases files didn't give.
type bitWriter struct {
	b []byte
	n int
}

func (w *bitWriter) bits(v uint64, n int) *bitWriter {
	for i := n - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>i&1) << (7 - w.n%8)
		w.n++
	}
	return w
}

func (w *bitWriter) ue(v uint64) *bitWriter {
	v++
	n := 0
	for x := v; x > 1; x >>= 1 {
		n++
	}
	return w.bits(0, n).bits(v, n+1)
}

// An SPS says whether pictures may be shown out of decode order: by its
// VUI's max_num_reorder_frames; never with pic_order_cnt_type 2 or in
// Baseline; maybe when it says nothing of it, or can't be read.
func TestH264Reorders(t *testing.T) {
	// Main profile, up to pic_order_cnt_type, then what follows.
	main := func(pocType uint64) *bitWriter {
		return new(bitWriter).bits(0x67, 8).bits(77, 8).bits(0x28, 16).ue(0).ue(0).ue(pocType)
	}
	rest := func(w *bitWriter) *bitWriter {
		// log2_max_poc_lsb, refs, gaps, size, frame_mbs_only, direct_8x8, no cropping
		return w.ue(2).ue(4).bits(0, 1).ue(44).ue(35).bits(1, 1).bits(1, 1).bits(0, 1)
	}
	noVUI := rest(main(0)).bits(0, 1).bits(1, 1)
	pocType2 := main(2).bits(1, 1)
	baseline := new(bitWriter).bits(0x67, 8).bits(66, 8).bits(0xc0, 8).bits(0x1e, 8).ue(0).ue(0).ue(0).ue(2).bits(1, 1)
	for _, c := range []struct {
		name string
		sps  []byte
		want bool
	}{
		{"High, B-frames", spsReordering, true},
		{"Main, none reordered", spsNotReordering, false},
		{"pic_order_cnt_type 2", pocType2.b, false},
		{"Baseline", baseline.b, false},
		{"no VUI", noVUI.b, true},
		{"cut short", spsNotReordering[:10], true},
		{"empty", nil, true},
	} {
		if got := h264Reorders(c.sps); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// The SPS is found in Annex B, avcC and length-prefixed NAL units.
func TestH264SPS(t *testing.T) {
	sps := spsNotReordering
	avcC := append([]byte{1, 0x4d, 0x40, 0x33, 0xff, 0xe1, 0, byte(len(sps))}, sps...)
	lengths := append(append([]byte{0, 0, 0, 3, 0x09, 0x10, 0x00, 0, 0, 0, byte(len(sps))}, sps...), 0, 0, 0, 1, 0x65)
	annexB := append(append([]byte{0, 0, 0, 1, 0x09, 0x10, 0, 0, 1}, sps...), 0, 0, 0, 1, 0x68, 0xee)
	// A first NAL unit of 300 bytes: its length reads as a start code.
	sei := append([]byte{0, 0, 1, 44, 0x06}, bytes.Repeat([]byte{0x11}, 299)...)
	long := append(append(sei, 0, 0, 0, byte(len(sps))), sps...)
	for name, b := range map[string][]byte{"annex B": annexB, "avcC": avcC, "lengths": lengths, "a long first length": long} {
		if got := h264SPS(b); string(got) != string(sps) {
			t.Errorf("%s: %x", name, got)
		}
	}
	if h264SPS([]byte{0, 0, 1, 0x65, 0x88}) != nil {
		t.Error("a slice alone")
	}
}
