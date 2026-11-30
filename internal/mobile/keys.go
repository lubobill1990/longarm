package mobile

import (
	"fmt"
	"strings"
)

// The desktop viewer's keys by name (the phone app's key bar, web/src/mobile
// keys.ts names them): PC/AT set-1 scan codes, 0xE0xx extended; the
// characters of a US keyboard's keys for a key with Ctrl / Alt / Win (text
// without them goes as Unicode: Text).
var scanCodes = map[string]int{
	"esc": 0x01, "tab": 0x0F, "enter": 0x1C, "backspace": 0x0E, "space": 0x39, " ": 0x39,
	"up": 0xE048, "down": 0xE050, "left": 0xE04B, "right": 0xE04D,
	"home": 0xE047, "end": 0xE04F, "pgup": 0xE049, "pgdn": 0xE051, "ins": 0xE052, "del": 0xE053,
	"f1": 0x3B, "f2": 0x3C, "f3": 0x3D, "f4": 0x3E, "f5": 0x3F, "f6": 0x40, "f7": 0x41, "f8": 0x42,
	"f9": 0x43, "f10": 0x44, "f11": 0x57, "f12": 0x58,
	"win": 0xE05B, "ctrl": 0x1D, "alt": 0x38, "shift": 0x2A, "caps": 0x3A, "menu": 0xE05D,
	"-": 0x0C, "=": 0x0D, "[": 0x1A, "]": 0x1B, ";": 0x27, "'": 0x28, "`": 0x29, "\\": 0x2B,
	",": 0x33, ".": 0x34, "/": 0x35,
}

func init() {
	for i, c := range "123456789" {
		scanCodes[string(c)] = 0x02 + i
	}
	scanCodes["0"] = 0x0B
	for row, keys := range map[int]string{0x10: "qwertyuiop", 0x1E: "asdfghjkl", 0x2C: "zxcvbnm"} {
		for i, c := range keys {
			scanCodes[string(c)] = row + i
		}
	}
}

// modifier order: pressed in this order, released in reverse
var modOrder = []string{"ctrl", "alt", "shift", "win"}

// keyPresses: the scan codes for key with mods ("ctrl,shift"), down then up.
func keyPresses(key, mods string) ([]keyPress, error) {
	scan, ok := scanCodes[strings.ToLower(key)]
	if !ok {
		return nil, fmt.Errorf("no key %q", key)
	}
	var held []int
	for _, m := range modOrder {
		if strings.Contains(","+mods+",", ","+m+",") {
			held = append(held, scanCodes[m])
		}
	}
	var out []keyPress
	for _, s := range held {
		out = append(out, keyPress{s, true})
	}
	out = append(out, keyPress{scan, true}, keyPress{scan, false})
	for i := len(held) - 1; i >= 0; i-- {
		out = append(out, keyPress{held[i], false})
	}
	return out, nil
}

type keyPress struct {
	scan int
	down bool
}

// Press presses and releases a key by name ("esc", "f5", "a", "tab") with
// modifiers ("ctrl,alt,shift,win", any of them).
func (d *Desktop) Press(key, mods string) error {
	ps, err := keyPresses(key, mods)
	if err != nil {
		return err
	}
	for _, p := range ps {
		d.Key(p.scan, p.down)
	}
	return nil
}
