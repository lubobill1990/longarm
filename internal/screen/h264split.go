package screen

// auSplitter cuts an H.264 byte stream (Annex B) into access units, for an
// encoder that writes a stream rather than handing over pictures
// (Android's screenrecord). A NAL unit is whole only when the next one
// starts, so the last one waits for flush: the writer paused, what came is
// whole.
type auSplitter struct {
	buf   []byte   // output not yet cut into NAL units
	au    []byte   // the access unit being put together
	vcl   bool     // au has a picture's slice
	ready [][]byte // whole access units
}

func (a *auSplitter) write(b []byte) {
	a.buf = append(a.buf, b...)
	a.cut(false)
}

// flush takes what came as whole: its last NAL unit and access unit.
func (a *auSplitter) flush() { a.cut(true) }

// reset drops what is not whole (a new stream begins).
func (a *auSplitter) reset() { a.buf, a.au, a.vcl = a.buf[:0], nil, false }

// next takes the oldest whole access unit.
func (a *auSplitter) next() ([]byte, bool) {
	if len(a.ready) == 0 {
		return nil, false
	}
	au := a.ready[0]
	a.ready = a.ready[1:]
	return au, true
}

func (a *auSplitter) cut(all bool) {
	for {
		start := startCode(a.buf, 0)
		if start < 0 {
			break
		}
		end := startCode(a.buf, start+3)
		if end < 0 {
			if !all || start+3 >= len(a.buf) {
				break
			}
			end = len(a.buf)
		}
		a.nal(a.buf[start:end])
		a.buf = a.buf[end:]
	}
	if all && a.vcl {
		a.ready = append(a.ready, a.au)
		a.au, a.vcl = nil, false
	}
}

// startCode is where the next 00 00 01 (or 00 00 00 01) at or after from
// begins, -1: none.
func startCode(b []byte, from int) int {
	for i := from; i+2 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			if i > from && b[i-1] == 0 {
				return i - 1
			}
			return i
		}
	}
	return -1
}

// nal adds one NAL unit (with its start code); one that begins a new
// access unit (H.264 7.4.1.2.3) makes the one before whole.
func (a *auSplitter) nal(n []byte) {
	h := 2 // the start code's last byte
	if n[2] == 0 {
		h = 3
	}
	if h+1 >= len(n) {
		return
	}
	typ := n[h+1] & 0x1F
	first := false
	switch typ {
	case 6, 7, 8, 9: // SEI, SPS, PPS, delimiter
		first = true
	case 1, 5: // a slice: a picture's first when first_mb_in_slice is 0 (ue(v) "1")
		first = h+2 < len(n) && n[h+2]&0x80 != 0
	}
	if first && a.vcl {
		a.ready = append(a.ready, a.au)
		a.au, a.vcl = nil, false
	}
	if typ == 7 {
		// The SPS says the stream never reorders (spsvui.go): MediaCodec
		// makes no B frames unless asked to.
		a.au = append(append(a.au, n[:h+1]...), noReorderSPS(n[h+1:])...)
		return
	}
	a.au = append(a.au, n...)
	if typ == 1 || typ == 5 {
		a.vcl = true
	}
}
