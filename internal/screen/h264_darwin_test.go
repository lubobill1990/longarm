//go:build darwin

package screen

import "testing"

// VideoToolbox's own SPS comes out saying the stream never reorders
// (spsvui.go): the rewrite reads what this macOS writes.
func TestVTSPSNoReorder(t *testing.T) {
	const w, h = 640, 360
	enc, err := NewH264Encoder(EncoderOptions{Width: w, Height: h, FPS: 30, Bitrate: 2_000_000})
	if err != nil {
		t.Skip("no VideoToolbox encoder:", err)
	}
	defer enc.Close()
	frame := make([]byte, w*h*4)
	for i := range frame {
		frame[i] = byte(i * 7)
	}
	enc.ForceKeyframe()
	au, err := enc.Encode(frame)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, nal := range annexBNALs(au) {
		if len(nal) == 0 || nal[0]&0x1f != 7 {
			continue
		}
		found = true
		sps, ok := parseSPS(unescapeRBSP(nal[1:]))
		t.Logf("SPS % x: %+v", nal, sps)
		if !ok || sps.restriction != 0 {
			t.Fatalf("the key frame's SPS does not say max_num_reorder_frames 0: %+v ok=%v", sps, ok)
		}
	}
	if !found {
		t.Fatal("no SPS in the key frame")
	}
}
