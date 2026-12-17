//go:build linux

package screen

import "testing"

func TestAndroidKeycodes(t *testing.T) {
	for _, c := range []struct {
		scan uint16
		code int
	}{
		{0x1E, 29},                                             // A
		{0x2C, 54},                                             // Z
		{0x02, 8},                                              // 1
		{0x0B, 7},                                              // 0
		{0x1C, 66},                                             // Enter
		{0x01, 111},                                            // Esc
		{0x0E, 67},                                             // Backspace
		{0x39, 62},                                             // Space
		{0x3B, 131},                                            // F1
		{0x58, 142},                                            // F12
		{0xE048, 19}, {0xE050, 20}, {0xE04B, 21}, {0xE04D, 22}, // arrows
		{0xE053, 112},                                      // Delete
		{0x1D, 113}, {0x2A, 59}, {0x38, 57}, {0xE05B, 117}, // modifiers
	} {
		if got := androidKeycode[evdevFromSet1(c.scan)]; got != c.code {
			t.Errorf("scan %#x: key code %d, want %d", c.scan, got, c.code)
		}
	}
	// Every key of the standard board has a key code.
	for scan := uint16(1); scan <= 0x58; scan++ {
		if scan == 0x54 || scan == 0x55 || scan == 0x56 {
			continue // not on a US PC keyboard
		}
		if androidKeycode[evdevFromSet1(scan)] == 0 {
			t.Errorf("scan %#x has no key code", scan)
		}
	}
	// Shift and a printable key: what it types.
	for scan, r := range map[uint16]rune{0x1E: 'A', 0x02: '!', 0x0B: ')', 0x35: '?', 0x29: '~'} {
		if got := usShifted[evdevFromSet1(scan)]; got != r {
			t.Errorf("Shift+%#x types %q, want %q", scan, got, r)
		}
	}
	for _, ev := range []uint16{29, 42, 56, 125} {
		if !androidModifier(ev) {
			t.Errorf("%d is a modifier", ev)
		}
	}
}
