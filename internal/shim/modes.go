package shim

import (
	"strconv"

	"longarm/internal/attach"
)

// modes follows the terminal modes a program sets with escape sequences
// (DECSET / DECRST and the keypad's ESC = / ESC >) as a terminal reading
// its output would - xterm.js, the one the phone app and the Sessions
// window use. The ring's start has one (hub.start): a program sets its
// modes once - Claude Code its mouse reporting - and once that output has
// left the ring, a re-attached terminal (reset before the replay) would
// not be in them: a phone's swipes and taps would reach nothing. The
// replay starts with what restores them (prefix).
//
// It parses a byte stream in any pieces (a sequence may be split across
// writes); bytes outside escape sequences are ignored. The zero modes are
// those of a terminal just reset.
type modes struct {
	st int // parser state (ground, esc, escInt, csi, osc, str)

	// the CSI so far: its private marker (?), its intermediate byte, the
	// parameter being read and the tracked ones read (bounded); bad: not
	// a sequence that sets a mode
	priv  bool
	inter byte
	bad   bool
	n     int // bytes of it
	cur   int
	nums  []int

	appCursor bool // ?1 DECCKM
	nowrap    bool // ?7 reset: no autowrap
	hidden    bool // ?25 reset: the cursor hidden
	keypad    bool // ESC = / ?66: application keypad
	alt       bool // ?47 / ?1047 / ?1049: the alternate screen
	mouse     int  // 0, 9, 1000, 1002 or 1003: mouse reporting (one at a time)
	mouseEnc  int  // 0, 1006 or 1016: the reports' encoding (xterm.js has no 1005, 1015)
	focus     bool // ?1004 focus in / out reports
	paste     bool // ?2004 bracketed paste
}

const (
	ground = iota
	esc    // after ESC
	escInt // ESC and intermediate bytes (ESC ( B ...)
	csi    // ESC [
	osc    // ESC ]: up to BEL or ESC \
	str    // DCS, SOS, PM, APC: up to ESC \
)

// maxNums bounds the tracked parameters of one CSI kept.
const maxNums = 64

// write takes in more of the program's output.
func (m *modes) write(p []byte) {
	for _, b := range p {
		m.byte(b)
	}
}

// settle takes in bytes of p while a sequence is in progress: the count
// taken. A ring that starts there starts outside of any sequence.
func (m *modes) settle(p []byte) int {
	n := 0
	for n < len(p) && m.st != ground {
		m.byte(p[n])
		n++
	}
	return n
}

func (m *modes) byte(b byte) {
	if b == 0x18 || b == 0x1a { // CAN, SUB: abort a sequence
		m.st = ground
		return
	}
	switch m.st {
	case ground:
		if b == 0x1b {
			m.st = esc
		}
	case esc:
		switch {
		case b == '[':
			m.st = csi
			m.priv, m.inter, m.bad, m.n, m.cur, m.nums = false, 0, false, 0, 0, m.nums[:0]
		case b == ']':
			m.st = osc
		case b == 'P' || b == '_' || b == '^' || b == 'X':
			m.st = str
		case b == 0x1b:
		case b >= 0x20 && b <= 0x2f:
			m.st = escInt
		default:
			m.st = ground
			switch b {
			case '=':
				m.keypad = true
			case '>':
				m.keypad = false
			case 'c': // RIS: a full reset
				*m = modes{nums: m.nums}
			}
		}
	case escInt:
		if b == 0x1b {
			m.st = esc
		} else if b < 0x20 || b > 0x2f {
			m.st = ground
		}
	case csi:
		m.csiByte(b)
	case osc, str:
		// ESC ends it (ESC \ is ST) and starts a sequence, as in a
		// terminal; BEL ends an OSC
		if b == 0x1b {
			m.st = esc
		} else if b == 0x07 && m.st == osc {
			m.st = ground
		}
	}
}

// csiByte is a byte of a CSI sequence.
func (m *modes) csiByte(b byte) {
	if b < 0x20 { // C0 controls are carried out within it
		if b == 0x1b {
			m.st = esc
		}
		return
	}
	first := m.n == 0
	m.n++
	switch {
	case b >= '0' && b <= '9':
		if m.inter != 0 {
			m.bad = true
		}
		m.cur = min(m.cur*10+int(b-'0'), 1<<20)
	case b == ';':
		m.param()
	case b == '?' && first:
		m.priv = true
	case b >= 0x3a && b <= 0x3f: // a sub-parameter, another private marker
		m.bad = true
	case b >= 0x20 && b <= 0x2f:
		if m.inter != 0 {
			m.bad = true
		}
		m.inter = b
	case b >= 0x40 && b <= 0x7e:
		m.st = ground
		m.param()
		m.final(b)
	default: // DEL
		m.n--
	}
}

// param ends a CSI parameter: kept if it is a mode tracked.
func (m *modes) param() {
	n := m.cur
	m.cur = 0
	switch n {
	case 1, 7, 25, 66, 47, 1047, 1049, 9, 1000, 1002, 1003, 1006, 1016, 1004, 2004:
		if len(m.nums) < maxNums {
			m.nums = append(m.nums, n)
		}
	}
}

// final is a CSI sequence's end: DECSET / DECRST with every parameter
// applied, DECSTR; else nothing.
func (m *modes) final(b byte) {
	switch {
	case m.bad:
	case !m.priv && m.inter == '!' && m.n == 2 && b == 'p':
		// DECSTR, a soft reset, as xterm.js's: not the mouse nor the screen
		m.appCursor, m.nowrap, m.hidden, m.keypad, m.focus, m.paste = false, false, false, false, false, false
	case m.priv && m.inter == 0 && (b == 'h' || b == 'l'):
		on := b == 'h'
		for _, n := range m.nums {
			m.set(n, on)
		}
	}
}

func (m *modes) set(n int, on bool) {
	switch n {
	case 1:
		m.appCursor = on
	case 7:
		m.nowrap = !on
	case 25:
		m.hidden = !on
	case 66:
		m.keypad = on
	case 47, 1047, 1049:
		m.alt = on
	case 9, 1000, 1002, 1003:
		// as xterm.js: setting one replaces the other, resetting any ends it
		m.mouse = 0
		if on {
			m.mouse = n
		}
	case 1006, 1016:
		m.mouseEnc = 0
		if on {
			m.mouseEnc = n
		}
	case 1004:
		m.focus = on
	case 2004:
		m.paste = on
	}
}

// prefix is what puts a terminal that was just reset into these modes,
// after attach.ModesMark (the client knows the modes come from here, even
// when it is nothing else): the alternate screen first (the replay then
// draws on it), nothing for a mode at its default.
func (m *modes) prefix() []byte {
	b := []byte(attach.ModesMark)
	set := func(n int, on bool) {
		c := byte('l')
		if on {
			c = 'h'
		}
		b = append(b, "\x1b[?"...)
		b = strconv.AppendInt(b, int64(n), 10)
		b = append(b, c)
	}
	if m.alt {
		set(1049, true)
	}
	if m.appCursor {
		set(1, true)
	}
	if m.keypad {
		b = append(b, "\x1b="...)
	}
	if m.nowrap {
		set(7, false)
	}
	if m.hidden {
		set(25, false)
	}
	if m.mouse != 0 {
		set(m.mouse, true)
	}
	if m.mouseEnc != 0 {
		set(m.mouseEnc, true)
	}
	if m.focus {
		set(1004, true)
	}
	if m.paste {
		set(2004, true)
	}
	return b
}
