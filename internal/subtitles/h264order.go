package subtitles

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// An H.264 picture can be shown in another order than it's decoded
// (B-frames). A container like Matroska or MP4 gives each one its display
// time; AVI gives none, and a remux has ffmpeg make them up from the decode
// times (-fflags +genpts), which puts reordered pictures out of order. So
// an AVI's H.264 is remuxed only when its sequence parameter set (SPS) says
// no picture is ever reordered: its pictures' order is their decode order
// (pic_order_cnt_type 2, or baseline, which has no B-frames), or its VUI
// says max_num_reorder_frames is 0. Without an SPS to read, or one that
// can't be read, the file isn't remuxed.

// h264SPS finds the first sequence parameter set in b: H.264 in Annex B
// (NAL units after start codes), an avcC record, or NAL units each after
// its length in 4 bytes. Nil when it has none.
func h264SPS(b []byte) []byte {
	// avcC: version 1, then the profile, compatibility and level, the
	// length size, and the SPS count and lengths.
	if len(b) > 8 && b[0] == 1 && b[5]&0x1f > 0 {
		if n := int(binary.BigEndian.Uint16(b[6:8])); n > 0 && 8+n <= len(b) && b[8]&0x1f == 7 {
			return b[8 : 8+n]
		}
	}
	// A first length of 256 to 511 reads as a start code too: lengths that
	// lead exactly to the end, each to a NAL unit, are lengths.
	if sps, ok := lengthNALs(b); ok && bytes.HasPrefix(b, []byte{0, 0, 1}) {
		return sps
	}
	// Annex B starts with a start code; a length of 1 holds one too.
	if i := bytes.Index(b, []byte{0, 0, 1}); i >= 0 && i <= 1 && bytes.Count(b[:i], []byte{0}) == i {
		for b = b[i+3:]; len(b) > 0; {
			end := bytes.Index(b, []byte{0, 0, 1})
			nal := b
			if end >= 0 {
				nal = b[:end]
			}
			if len(nal) > 0 && nal[0]&0x1f == 7 {
				return bytes.TrimRight(nal, "\x00")
			}
			if end < 0 {
				break
			}
			b = b[end+3:]
		}
		return nil
	}
	for len(b) >= 4 {
		n := int(binary.BigEndian.Uint32(b))
		if n <= 0 || n > len(b)-4 {
			return nil
		}
		if b[4]&0x1f == 7 {
			return b[4 : 4+n]
		}
		b = b[4+n:]
	}
	return nil
}

// lengthNALs reads b as NAL units each after its length in 4 bytes: the
// first SPS, and whether the lengths lead exactly to b's end, each to a
// NAL unit (its forbidden bit clear).
func lengthNALs(b []byte) (sps []byte, ok bool) {
	for len(b) > 0 {
		if len(b) < 5 {
			return nil, false
		}
		n := int(binary.BigEndian.Uint32(b))
		if n <= 0 || n > len(b)-4 || b[4]&0x80 != 0 {
			return nil, false
		}
		if sps == nil && b[4]&0x1f == 7 {
			sps = b[4 : 4+n]
		}
		b = b[4+n:]
	}
	return sps, true
}

// h264Reorders says whether an SPS (its NAL unit, header byte first) may
// have pictures shown out of decode order; true when it can't be read.
func h264Reorders(sps []byte) bool {
	r := &bitReader{b: unescapeRBSP(sps)}
	r.bits(8) // the NAL unit's header
	profile := r.bits(8)
	r.bits(16) // constraint flags and level
	r.ue()     // seq_parameter_set_id
	switch profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma := r.ue() // chroma_format_idc
		if chroma == 3 {
			r.bits(1) // separate_colour_plane_flag
		}
		r.ue()              // bit_depth_luma_minus8
		r.ue()              // bit_depth_chroma_minus8
		r.bits(1)           // qpprime_y_zero_transform_bypass_flag
		if r.bits(1) == 1 { // seq_scaling_matrix_present_flag
			lists := 8
			if chroma == 3 {
				lists = 12
			}
			for i := 0; i < lists; i++ {
				if r.bits(1) == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					last, next := int64(8), int64(8)
					for j := 0; j < size && next != 0; j++ {
						next = (last + r.se() + 256) % 256
						if next != 0 {
							last = next
						}
					}
				}
			}
		}
	}
	r.ue()          // log2_max_frame_num_minus4
	switch r.ue() { // pic_order_cnt_type
	case 0:
		r.ue() // log2_max_pic_order_cnt_lsb_minus4
	case 1:
		r.bits(1) // delta_pic_order_always_zero_flag
		r.se()    // offset_for_non_ref_pic
		r.se()    // offset_for_top_to_bottom_field
		for n := r.ue(); n > 0 && r.err == nil; n-- {
			r.se()
		}
	case 2:
		// Display order is decode order.
		return r.err != nil
	}
	if profile == 66 {
		// Baseline: no B-frames.
		return r.err != nil
	}
	r.ue()              // max_num_ref_frames
	r.bits(1)           // gaps_in_frame_num_value_allowed_flag
	r.ue()              // pic_width_in_mbs_minus1
	r.ue()              // pic_height_in_map_units_minus1
	if r.bits(1) == 0 { // frame_mbs_only_flag
		r.bits(1) // mb_adaptive_frame_field_flag
	}
	r.bits(1)           // direct_8x8_inference_flag
	if r.bits(1) == 1 { // frame_cropping_flag
		r.ue()
		r.ue()
		r.ue()
		r.ue()
	}
	if r.bits(1) == 0 { // vui_parameters_present_flag
		return true
	}
	if r.bits(1) == 1 { // aspect_ratio_info_present_flag
		if r.bits(8) == 255 { // Extended_SAR
			r.bits(32)
		}
	}
	if r.bits(1) == 1 { // overscan_info_present_flag
		r.bits(1)
	}
	if r.bits(1) == 1 { // video_signal_type_present_flag
		r.bits(4)
		if r.bits(1) == 1 { // colour_description_present_flag
			r.bits(24)
		}
	}
	if r.bits(1) == 1 { // chroma_loc_info_present_flag
		r.ue()
		r.ue()
	}
	if r.bits(1) == 1 { // timing_info_present_flag
		r.bits(32)
		r.bits(32)
		r.bits(1)
	}
	nal, vcl := r.bits(1) == 1 && r.hrd(), false
	if r.bits(1) == 1 {
		vcl = r.hrd()
	}
	if nal || vcl {
		r.bits(1) // low_delay_hrd_flag
	}
	r.bits(1)           // pic_struct_present_flag
	if r.bits(1) == 0 { // bitstream_restriction_flag
		return true
	}
	r.bits(1) // motion_vectors_over_pic_boundaries_flag
	r.ue()    // max_bytes_per_pic_denom
	r.ue()    // max_bits_per_mb_denom
	r.ue()    // log2_max_mv_length_horizontal
	r.ue()    // log2_max_mv_length_vertical
	reorder := r.ue()
	return r.err != nil || reorder != 0
}

// unescapeRBSP takes out the emulation prevention bytes (00 00 03).
func unescapeRBSP(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

var errShortSPS = errors.New("subtitles: SPS cut short")

// bitReader reads an RBSP's bits, most significant first; past its end, it
// gives zeros and sets err.
type bitReader struct {
	b   []byte
	pos int
	err error
}

func (r *bitReader) bits(n int) uint64 {
	var v uint64
	for i := 0; i < n; i++ {
		if r.pos >= 8*len(r.b) {
			r.err = errShortSPS
			return 0
		}
		v = v<<1 | uint64(r.b[r.pos/8]>>(7-r.pos%8)&1)
		r.pos++
	}
	return v
}

// ue reads an unsigned Exp-Golomb number.
func (r *bitReader) ue() uint64 {
	zeros := 0
	for r.bits(1) == 0 {
		if r.err != nil || zeros >= 32 {
			r.err = errShortSPS
			return 0
		}
		zeros++
	}
	return (1<<zeros - 1) + r.bits(zeros)
}

// se reads a signed Exp-Golomb number.
func (r *bitReader) se() int64 {
	v := r.ue()
	if v%2 == 1 {
		return int64(v/2 + 1)
	}
	return -int64(v / 2)
}

// hrd skips hrd_parameters; true, for the flag that follows them.
func (r *bitReader) hrd() bool {
	n := r.ue() // cpb_cnt_minus1
	r.bits(8)   // bit_rate_scale, cpb_size_scale
	for i := uint64(0); i <= n && i < 32 && r.err == nil; i++ {
		r.ue()
		r.ue()
		r.bits(1)
	}
	r.bits(20) // four lengths of 5 bits
	return true
}
