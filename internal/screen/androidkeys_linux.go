//go:build linux

package screen

// Android key codes (android.view.KeyEvent) for the keys an Android worker
// types with the input command (input_android.go): the evdev codes'
// Android meaning in Generic.kl, the layout Android gives a keyboard it
// does not know.

// androidKeycode: evdev key codes to Android's.
var androidKeycode = func() map[uint16]int {
	m := map[uint16]int{}
	letters := []uint16{30, 48, 46, 32, 18, 33, 34, 35, 23, 36, 37, 38, 50, 49, 24, 25, 16, 19, 31, 20, 22, 47, 17, 45, 21, 44}
	for i, c := range letters {
		m[c] = 29 + i // KEYCODE_A..Z
	}
	for i := 1; i <= 9; i++ {
		m[uint16(1+i)] = 7 + i // KEYCODE_1..9
	}
	m[11] = 7 // KEYCODE_0
	for i := 0; i < 10; i++ {
		m[uint16(59+i)] = 131 + i // F1..F10
	}
	for ev, code := range map[uint16]int{
		87: 141, 88: 142, // F11, F12
		1: 111, 14: 67, 15: 61, 28: 66, 57: 62, // Esc, Backspace, Tab, Enter, Space
		12: 69, 13: 70, 26: 71, 27: 72, 43: 73, 39: 74, 40: 75, 41: 68, 51: 55, 52: 56, 53: 76, // - = [ ] \ ; ' ` , . /
		58: 115, 69: 143, 70: 116, 99: 120, 119: 121, // Caps Lock, Num Lock, Scroll Lock, SysRq, Pause
		110: 124, 111: 112, 102: 122, 107: 123, 104: 92, 109: 93, // Insert, Delete, Home, End, Page Up / Down
		103: 19, 108: 20, 105: 21, 106: 22, // arrows
		29: 113, 97: 114, 42: 59, 54: 60, 56: 57, 100: 58, 125: 117, 126: 118, 127: 82, // modifiers, Menu
		82: 144, 79: 145, 80: 146, 81: 147, 75: 148, 76: 149, 77: 150, 71: 151, 72: 152, 73: 153, // keypad 0-9
		98: 154, 55: 155, 74: 156, 78: 157, 83: 158, 96: 160, // keypad / * - + . Enter
	} {
		m[ev] = code
	}
	return m
}()

// androidModifier: Ctrl, Shift, Alt, the Windows keys.
func androidModifier(ev uint16) bool {
	switch ev {
	case 29, 97, 42, 54, 56, 100, 125, 126:
		return true
	}
	return false
}

// usShifted: what a key types with Shift on a US keyboard.
var usShifted = func() map[uint16]rune {
	m := map[uint16]rune{}
	letters := []uint16{30, 48, 46, 32, 18, 33, 34, 35, 23, 36, 37, 38, 50, 49, 24, 25, 16, 19, 31, 20, 22, 47, 17, 45, 21, 44}
	for i, c := range letters {
		m[c] = rune('A' + i)
	}
	for i, r := range "!@#$%^&*()" {
		m[uint16(2+i)] = r
	}
	for ev, r := range map[uint16]rune{12: '_', 13: '+', 26: '{', 27: '}', 43: '|', 39: ':', 40: '"', 41: '~', 51: '<', 52: '>', 53: '?'} {
		m[ev] = r
	}
	return m
}()
