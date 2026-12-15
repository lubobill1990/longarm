package screen

import (
	"bytes"
	"testing"
)

// testSPS builds an SPS NAL unit: profile, pic_order_cnt_type, max_num_ref_frames,
// and vui (nil: no VUI) writing the VUI after vui_parameters_present_flag.
func testSPS(profile, poc, refs int, scaling bool, vui func(w *bitWriter)) []byte {
	w := &bitWriter{}
	w.u(8, profile)
	w.u(8, 0)  // constraint flags
	w.u(8, 40) // level 4.0 (1080p)
	w.ue(0)    // sps id
	if profile == 100 {
		w.ue(1) // chroma 4:2:0
		w.ue(0)
		w.ue(0)
		w.u(1, 0)
		if scaling {
			w.u(1, 1)
			for i := 0; i < 8; i++ {
				if i == 0 {
					w.u(1, 1)
					for j := 0; j < 16; j++ {
						w.se(1) // a list of increasing scales
					}
				} else {
					w.u(1, 0)
				}
			}
		} else {
			w.u(1, 0)
		}
	}
	w.ue(0)   // log2_max_frame_num_minus4
	w.ue(poc) // pic_order_cnt_type
	switch poc {
	case 0:
		w.ue(2)
	case 1:
		w.u(1, 0)
		w.se(-1)
		w.se(2)
		w.ue(2)
		w.se(3)
		w.se(-4)
	}
	w.ue(refs)
	w.u(1, 0)
	w.ue(119) // 1920 wide
	w.ue(67)  // 1088 high
	w.u(1, 1) // frame_mbs_only
	w.u(1, 1) // direct_8x8
	w.u(1, 1) // cropping: to 1080
	w.ue(0)
	w.ue(0)
	w.ue(0)
	w.ue(4)
	if vui == nil {
		w.u(1, 0)
	} else {
		w.u(1, 1)
		vui(w)
	}
	w.u(1, 1) // stop bit
	return append([]byte{0x67}, escapeRBSP(w.bytes())...)
}

func timingVUI(reorder int) func(w *bitWriter) { // reorder -1: no bitstream restriction
	return func(w *bitWriter) {
		w.u(1, 1) // aspect ratio
		w.u(8, 255)
		w.u(16, 4)
		w.u(16, 3)
		w.u(1, 0) // overscan
		w.u(1, 1) // video signal
		w.u(3, 5)
		w.u(1, 0)
		w.u(1, 1)
		w.u(8, 1)
		w.u(8, 1)
		w.u(8, 1)
		w.u(1, 0) // chroma loc
		w.u(1, 1) // timing
		w.u(32, 1)
		w.u(32, 120)
		w.u(1, 0)
		w.u(1, 1) // nal hrd
		w.ue(0)
		w.u(4, 0)
		w.u(4, 0)
		w.ue(1000)
		w.ue(2000)
		w.u(1, 0)
		w.u(5, 23)
		w.u(5, 23)
		w.u(5, 23)
		w.u(5, 24)
		w.u(1, 0) // vcl hrd
		w.u(1, 0) // low delay
		w.u(1, 0) // pic struct
		if reorder >= 0 {
			w.u(1, 1)
			w.u(1, 1)
			w.ue(2)
			w.ue(1)
			w.ue(16)
			w.ue(16)
			w.ue(reorder)
			w.ue(max(reorder, 1))
		} else {
			w.u(1, 0)
		}
	}
}

func TestNoReorderSPS(t *testing.T) {
	for _, c := range []struct {
		name         string
		profile, poc int
		scaling      bool
		vui          func(w *bitWriter)
	}{
		{"baseline, poc 2, no VUI", 66, 2, false, nil},
		{"high, poc 0, no VUI", 100, 0, false, nil},
		{"high, poc 1, scaling list", 100, 1, true, nil},
		{"high, VUI with timing and HRD", 100, 0, false, timingVUI(-1)},
		{"a restriction allowing 2 reordered frames", 100, 0, false, timingVUI(2)},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := testSPS(c.profile, c.poc, 1, c.scaling, c.vui)
			before, ok := parseSPS(unescapeRBSP(in[1:]))
			if !ok || before.restriction == 0 {
				t.Fatalf("test SPS: %+v %v", before, ok)
			}
			out := noReorderSPS(in)
			after, ok := parseSPS(unescapeRBSP(out[1:]))
			if !ok || after.restriction != 0 || after.maxRefFrames != 1 {
				t.Fatalf("rewritten: %+v %v (% x)", after, ok, out)
			}
			// Everything before the VUI flag (and the VUI up to the
			// restriction) is the same bits.
			a, b := unescapeRBSP(in[1:]), unescapeRBSP(out[1:])
			end := before.vuiFlag
			if before.vuiStart >= 0 {
				end = before.restrictionFlag
			}
			for i := 0; i < end; i++ {
				if i == before.vuiFlag {
					continue
				}
				if (a[i/8]>>(7-i%8))&1 != (b[i/8]>>(7-i%8))&1 {
					t.Fatalf("bit %d changed", i)
				}
			}
			if !bytes.Equal(noReorderSPS(out), out) {
				t.Fatal("a second rewrite changed it again")
			}
		})
	}
}

func TestNoReorderSPSLeavesAlone(t *testing.T) {
	restricted := testSPS(100, 0, 1, false, timingVUI(0))
	if got := noReorderSPS(restricted); !bytes.Equal(got, restricted) {
		t.Fatal("an SPS that says so already was rewritten")
	}
	pps := []byte{0x68, 0xee, 0x3c, 0x80}
	if got := noReorderSPS(pps); !bytes.Equal(got, pps) {
		t.Fatal("a PPS was rewritten")
	}
	cut := testSPS(100, 0, 1, false, timingVUI(-1))[:9]
	if got := noReorderSPS(cut); !bytes.Equal(got, cut) {
		t.Fatal("a truncated SPS was rewritten")
	}
	more := append(testSPS(66, 2, 1, false, nil), 0x55) // syntax after the trailing bits
	if got := noReorderSPS(more); !bytes.Equal(got, more) {
		t.Fatal("an SPS with more than this parser knows was rewritten")
	}
}

func TestEscapeRBSP(t *testing.T) {
	raw := []byte{0, 0, 0, 0, 0, 1, 0, 0, 2, 0, 0, 3, 0, 0, 4, 0, 0}
	esc := escapeRBSP(raw)
	for i := 2; i < len(esc); i++ {
		if esc[i-2] == 0 && esc[i-1] == 0 && esc[i] <= 2 {
			t.Fatalf("start code emulation at %d: % x", i, esc)
		}
	}
	if got := unescapeRBSP(esc); !bytes.Equal(got, raw) {
		t.Fatalf("round trip: % x", got)
	}
}
