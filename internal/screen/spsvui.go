package screen

// H.264 decoders may hold pictures back for reordering unless the
// sequence parameter set says the stream never reorders (VUI
// bitstream_restriction: max_num_reorder_frames 0). VideoToolbox leaves it
// out, so the Media Foundation decoder showed every picture about three
// frames late - and as frames come only when the screen changes, the end
// of a movement stayed hidden for seconds. noReorderSPS adds it, as
// WebRTC's SpsVuiRewriter does; the stream never has B frames
// (AllowFrameReordering is off).

// noReorderSPS returns the SPS NAL unit nal saying max_num_reorder_frames 0
// and max_dec_frame_buffering max_num_ref_frames; nal itself when it says
// so already, or cannot be read (an SPS this parser does not know stays as
// it was).
func noReorderSPS(nal []byte) []byte {
	if len(nal) < 4 || nal[0]&0x1f != 7 {
		return nal
	}
	rbsp := unescapeRBSP(nal[1:])
	sps, ok := parseSPS(rbsp)
	if !ok || sps.restriction == 0 {
		return nal
	}
	w := &bitWriter{}
	if sps.restriction > 0 {
		// A restriction that allows reordering: the same, but none.
		w.copyBits(rbsp, 0, sps.reorderAt)
		w.ue(0)                // max_num_reorder_frames
		w.ue(sps.decBuffering) // max_dec_frame_buffering as it was
		w.u(1, 1)              // rbsp_stop_one_bit
		return append([]byte{nal[0]}, escapeRBSP(w.bytes())...)
	}
	w.copyBits(rbsp, 0, sps.vuiFlag)
	w.u(1, 1) // vui_parameters_present_flag
	if sps.vuiStart >= 0 {
		w.copyBits(rbsp, sps.vuiStart, sps.restrictionFlag) // the VUI as it was, up to bitstream_restriction_flag
	} else {
		// aspect_ratio_info, overscan_info, video_signal_type,
		// chroma_loc_info, timing_info, nal_hrd, vcl_hrd, pic_struct: none
		w.u(8, 0)
	}
	w.u(1, 1)                      // bitstream_restriction_flag
	w.u(1, 1)                      // motion_vectors_over_pic_boundaries_flag
	w.ue(2)                        // max_bytes_per_pic_denom (the default)
	w.ue(1)                        // max_bits_per_mb_denom (the default)
	w.ue(16)                       // log2_max_mv_length_horizontal (the default)
	w.ue(16)                       // log2_max_mv_length_vertical
	w.ue(0)                        // max_num_reorder_frames
	w.ue(max(sps.maxRefFrames, 1)) // max_dec_frame_buffering
	w.u(1, 1)                      // rbsp_stop_one_bit, then zeros to the byte
	return append([]byte{nal[0]}, escapeRBSP(w.bytes())...)
}

// spsInfo: where things are in an SPS's RBSP (bit offsets; -1: absent).
type spsInfo struct {
	maxRefFrames    int
	vuiFlag         int // vui_parameters_present_flag
	vuiStart        int // the VUI's first bit (-1: no VUI)
	restrictionFlag int // bitstream_restriction_flag (-1: no VUI)
	restriction     int // max_num_reorder_frames (-1: no restriction)
	reorderAt       int // where max_num_reorder_frames starts
	decBuffering    int // max_dec_frame_buffering
}

// parseSPS reads seq_parameter_set_data (ITU-T H.264 7.3.2.1.1, E.1.1)
// as far as the VUI's bitstream restriction.
func parseSPS(rbsp []byte) (spsInfo, bool) {
	s := spsInfo{vuiStart: -1, restrictionFlag: -1, restriction: -1}
	r := &bitReader{b: rbsp}
	profile := r.u(8)
	r.u(8) // constraint flags, reserved
	r.u(8) // level_idc
	r.ue() // seq_parameter_set_id
	switch profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma := r.ue()
		if chroma == 3 {
			r.u(1) // separate_colour_plane_flag
		}
		r.ue()           // bit_depth_luma_minus8
		r.ue()           // bit_depth_chroma_minus8
		r.u(1)           // qpprime_y_zero_transform_bypass_flag
		if r.u(1) == 1 { // seq_scaling_matrix_present_flag
			n := 8
			if chroma == 3 {
				n = 12
			}
			for i := 0; i < n; i++ {
				if r.u(1) == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					skipScalingList(r, size)
				}
			}
		}
	}
	r.ue()          // log2_max_frame_num_minus4
	switch r.ue() { // pic_order_cnt_type
	case 0:
		r.ue() // log2_max_pic_order_cnt_lsb_minus4
	case 1:
		r.u(1) // delta_pic_order_always_zero_flag
		r.se() // offset_for_non_ref_pic
		r.se() // offset_for_top_to_bottom_field
		for n := r.ue(); n > 0 && !r.bad; n-- {
			r.se()
		}
	}
	s.maxRefFrames = r.ue()
	r.u(1)           // gaps_in_frame_num_value_allowed_flag
	r.ue()           // pic_width_in_mbs_minus1
	r.ue()           // pic_height_in_map_units_minus1
	if r.u(1) == 0 { // frame_mbs_only_flag
		r.u(1) // mb_adaptive_frame_field_flag
	}
	r.u(1)           // direct_8x8_inference_flag
	if r.u(1) == 1 { // frame_cropping_flag
		r.ue()
		r.ue()
		r.ue()
		r.ue()
	}
	s.vuiFlag = r.pos
	if r.u(1) == 1 {
		s.vuiStart = r.pos
		if r.u(1) == 1 { // aspect_ratio_info_present_flag
			if r.u(8) == 255 { // Extended_SAR
				r.u(16)
				r.u(16)
			}
		}
		if r.u(1) == 1 { // overscan_info_present_flag
			r.u(1)
		}
		if r.u(1) == 1 { // video_signal_type_present_flag
			r.u(3)
			r.u(1)
			if r.u(1) == 1 { // colour_description_present_flag
				r.u(8)
				r.u(8)
				r.u(8)
			}
		}
		if r.u(1) == 1 { // chroma_loc_info_present_flag
			r.ue()
			r.ue()
		}
		if r.u(1) == 1 { // timing_info_present_flag
			r.u(32)
			r.u(32)
			r.u(1)
		}
		nal := r.u(1)
		if nal == 1 {
			skipHRD(r)
		}
		vcl := r.u(1)
		if vcl == 1 {
			skipHRD(r)
		}
		if nal == 1 || vcl == 1 {
			r.u(1) // low_delay_hrd_flag
		}
		r.u(1) // pic_struct_present_flag
		s.restrictionFlag = r.pos
		if r.u(1) == 1 {
			r.u(1) // motion_vectors_over_pic_boundaries_flag
			r.ue()
			r.ue()
			r.ue()
			r.ue()
			s.reorderAt = r.pos
			s.restriction = r.ue()  // max_num_reorder_frames
			s.decBuffering = r.ue() // max_dec_frame_buffering
		}
	}
	// rbsp_trailing_bits and nothing after: anything else is syntax this
	// parser does not know (an SPS extension), so it must not be rewritten.
	if r.u(1) != 1 {
		return s, false
	}
	for r.pos%8 != 0 {
		if r.u(1) != 0 {
			return s, false
		}
	}
	return s, !r.bad && r.pos == len(rbsp)*8
}

func skipScalingList(r *bitReader, size int) {
	last, next := 8, 8
	for j := 0; j < size && !r.bad; j++ {
		if next != 0 {
			next = (last + r.se() + 256) % 256
		}
		if next != 0 {
			last = next
		}
	}
}

func skipHRD(r *bitReader) {
	cpb := r.ue()
	r.u(4) // bit_rate_scale
	r.u(4) // cpb_size_scale
	for i := 0; i <= cpb && !r.bad; i++ {
		r.ue() // bit_rate_value_minus1
		r.ue() // cpb_size_value_minus1
		r.u(1) // cbr_flag
	}
	r.u(5) // initial_cpb_removal_delay_length_minus1
	r.u(5) // cpb_removal_delay_length_minus1
	r.u(5) // dpb_output_delay_length_minus1
	r.u(5) // time_offset_length
}

// unescapeRBSP drops the emulation prevention bytes (00 00 03 -> 00 00).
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

// escapeRBSP inserts them where two zero bytes precede a byte <= 3.
func escapeRBSP(b []byte) []byte {
	out := make([]byte, 0, len(b)+len(b)/64+1)
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c <= 3 {
			out = append(out, 3)
			zeros = 0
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

// bitReader reads MSB-first bits; past the end it sets bad and gives 0.
type bitReader struct {
	b   []byte
	pos int
	bad bool
}

func (r *bitReader) bit() int {
	if r.pos >= len(r.b)*8 {
		r.bad = true
		return 0
	}
	v := int(r.b[r.pos/8]>>(7-r.pos%8)) & 1
	r.pos++
	return v
}

func (r *bitReader) u(n int) int {
	v := 0
	for i := 0; i < n; i++ {
		v = v<<1 | r.bit()
	}
	return v
}

// ue is an unsigned Exp-Golomb code.
func (r *bitReader) ue() int {
	zeros := 0
	for r.bit() == 0 {
		if r.bad || zeros == 31 {
			r.bad = true
			return 0
		}
		zeros++
	}
	return 1<<zeros - 1 + r.u(zeros)
}

// se is a signed Exp-Golomb code.
func (r *bitReader) se() int {
	k := r.ue()
	if k%2 == 1 {
		return (k + 1) / 2
	}
	return -k / 2
}

// bitWriter writes MSB-first bits.
type bitWriter struct {
	b []byte
	n int // bits written
}

func (w *bitWriter) bit(v int) {
	if w.n%8 == 0 {
		w.b = append(w.b, 0)
	}
	if v != 0 {
		w.b[len(w.b)-1] |= 1 << (7 - w.n%8)
	}
	w.n++
}

func (w *bitWriter) u(n, v int) {
	for i := n - 1; i >= 0; i-- {
		w.bit(v >> i & 1)
	}
}

func (w *bitWriter) ue(v int) {
	x := v + 1
	n := 0
	for t := x; t > 1; t >>= 1 {
		n++
	}
	w.u(n, 0)
	w.u(n+1, x)
}

func (w *bitWriter) se(v int) {
	if v > 0 {
		w.ue(2*v - 1)
	} else {
		w.ue(-2 * v)
	}
}

// copyBits writes bits [from, to) of b.
func (w *bitWriter) copyBits(b []byte, from, to int) {
	for i := from; i < to; i++ {
		w.bit(int(b[i/8]>>(7-i%8)) & 1)
	}
}

// bytes is what was written, the last byte padded with zeros.
func (w *bitWriter) bytes() []byte { return w.b }
