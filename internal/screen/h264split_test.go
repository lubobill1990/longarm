package screen

import (
	"bytes"
	"testing"
)

func TestAUSplitter(t *testing.T) {
	sps := []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0x1f}
	pps := []byte{0, 0, 0, 1, 0x68, 0xee, 0x3c}
	idr := []byte{0, 0, 0, 1, 0x65, 0x88, 1, 2, 3}      // first_mb_in_slice 0
	idr2 := []byte{0, 0, 1, 0x65, 0x40, 4, 5}           // a second slice of the picture
	p1 := []byte{0, 0, 0, 1, 0x41, 0x9a, 6, 7}          // the next picture
	p2 := []byte{0, 0, 1, 0x41, 0x9b, 8, 0, 0, 3, 1, 9} // with an emulation prevention byte
	stream := bytes.Join([][]byte{sps, pps, idr, idr2, p1, p2}, nil)

	for _, chunk := range []int{1, 3, 7, len(stream)} {
		var a auSplitter
		var got [][]byte
		for i := 0; i < len(stream); i += chunk {
			a.write(stream[i:min(i+chunk, len(stream))])
			for au, ok := a.next(); ok; au, ok = a.next() {
				got = append(got, au)
			}
		}
		// p2's NAL unit is whole only when the stream pauses, and p1's access
		// unit only when p2's begins.
		if len(got) != 1 {
			t.Fatalf("chunk %d: %d access units before the pause, want 1", chunk, len(got))
		}
		a.flush()
		for au, ok := a.next(); ok; au, ok = a.next() {
			got = append(got, au)
		}
		if len(got) != 3 {
			t.Fatalf("chunk %d: %d access units, want 3", chunk, len(got))
		}
		want := [][]byte{bytes.Join([][]byte{sps, pps, idr, idr2}, nil), p1, p2}
		for i := range want {
			if !bytes.Equal(got[i], want[i]) {
				t.Errorf("chunk %d: access unit %d = % x, want % x", chunk, i, got[i], want[i])
			}
		}
		if !isKeyAU(got[0]) || isKeyAU(got[1]) {
			t.Errorf("chunk %d: key frames wrong", chunk)
		}
	}

	// A new stream drops the half access unit of the last one.
	var a auSplitter
	a.write(append(sps, idr[:6]...))
	a.reset()
	a.write(p1)
	a.flush()
	if au, _ := a.next(); !bytes.Equal(au, p1) {
		t.Errorf("after reset: % x", au)
	}
	// No pause flushes a stream without pictures.
	a.write(sps)
	a.flush()
	if _, ok := a.next(); ok {
		t.Error("an access unit without a slice")
	}
}

func isKeyAU(au []byte) bool {
	for i := 0; i+3 < len(au); i++ {
		if au[i] == 0 && au[i+1] == 0 && au[i+2] == 1 && au[i+3]&0x1F == 5 {
			return true
		}
	}
	return false
}
