package shim

import (
	"strconv"
	"strings"
)

// modes follows the terminal modes a program sets with escape sequences
// (DECSET / DECRST and the keypad's ESC = / ESC >) as a terminal reading
// its output would. The ring's start has one (hub.start): a program sets
// its modes once - Claude Code its mouse reporting - and once that output
// has left the ring, a re-attached terminal (reset before the replay)
// would not be in them: a phone's swipes and taps would reach nothing.
// The replay starts with what restores them (prefix).
//
// It parses a byte stream in any pieces (a sequence may be split across
// writes); bytes outside escape sequences are ignored. The zero modes are
// those of a terminal just reset.
type modes struct {
	st     int    // parser state (ground, esc, escInt, csi, str)
	params []byte // a CSI's parameter and intermediate bytes so far

	appCursor bool // ?1 DECCKM
	nowrap    bool // ?7 reset: no autowrap
	hidden    bool // ?25 reset: the cursor hidden
	keypad    bool // ESC = / ?66: application keypad
	alt       bool // ?47 / ?1047 / ?1049: the alternate screen
	mouse     int  // 0, 9, 1000, 1002 or 1003: mouse reporting (one at a time)
	mouseEnc  int  // 0, 1005, 1006, 1015 or 1016: the reports' encoding
	focus     bool // ?1004 focus in / out reports
	paste     bool // ?2004 bracketed paste
}

const (
	ground = iota
	esc    // after ESC
	csi    // ESC [
	str    // OSC, DCS, APC, PM, SOS: up to BEL or ESC \
	escInt // ESC and intermediate bytes (ESC ( B ...)
)

// maxParams bounds a CSI's parameter bytes; a longer one is not a mode.
const maxParams = 64

// write takes in more of the program's output.
func (m *modes) write(p []byte) {
	for _, b := range p {
		m.byte(b)
	}
}

// settle takes in bytes of p while a sequence is in progress (at most
// limit): the count taken. A ring that starts there starts outside of any
// sequence.
func (m *modes) settle(p []byte, limit int) int {
	n := 0
	for n < len(p) && n < limit && m.st != ground {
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
			m.st, m.params = csi, m.params[:0]
		case b == ']' || b == 'P' || b == '_' || b == '^' || b == 'X':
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
				*m = modes{params: m.params}
			}
		}
	case escInt:
		if b == 0x1b {
			m.st = esc
		} else if b < 0x20 || b > 0x2f {
			m.st = ground
		}
	case csi:
		switch {
		case b == 0x1b:
			m.st = esc
		case b >= 0x40 && b <= 0x7e:
			m.st = ground
			m.csi(b)
		case b >= 0x20 && b <= 0x3f:
			if len(m.params) <= maxParams { // one more: too long (csi)
				m.params = append(m.params, b)
			}
		}
	case str:
		// BEL ends it; ESC too (ESC \ is ST), and starts a sequence as in
		// a terminal
		if b == 0x07 {
			m.st = ground
		} else if b == 0x1b {
			m.st = esc
		}
	}
}

// csi is a complete CSI sequence with its final byte.
func (m *modes) csi(final byte) {
	p := string(m.params)
	if p == "!" && final == 'p' { // DECSTR: a soft reset
		m.appCursor, m.nowrap, m.hidden, m.keypad = false, false, false, false
		return
	}
	if (final != 'h' && final != 'l') || len(p) < 2 || len(p) > maxParams || p[0] != '?' {
		return
	}
	on := final == 'h'
	for _, f := range strings.Split(p[1:], ";") {
		n, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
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
		case 1005, 1006, 1015, 1016:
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
}

// prefix is what puts a terminal that was just reset into these modes:
// the alternate screen first (the replay then draws on it), nothing for a
// mode at its default.
func (m *modes) prefix() []byte {
	var b []byte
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
