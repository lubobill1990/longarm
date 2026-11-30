package mobile

import (
	"reflect"
	"testing"
)

func TestKeyPresses(t *testing.T) {
	ps, err := keyPresses("tab", "win")
	if err != nil {
		t.Fatal(err)
	}
	if want := []keyPress{{0xE05B, true}, {0x0F, true}, {0x0F, false}, {0xE05B, false}}; !reflect.DeepEqual(ps, want) {
		t.Errorf("Win+Tab: %v, want %v", ps, want)
	}
	ps, _ = keyPresses("C", "shift,ctrl")
	if want := []keyPress{{0x1D, true}, {0x2A, true}, {0x2E, true}, {0x2E, false}, {0x2A, false}, {0x1D, false}}; !reflect.DeepEqual(ps, want) {
		t.Errorf("Ctrl+Shift+C: %v, want %v", ps, want)
	}
	for key, scan := range map[string]int{"1": 0x02, "0": 0x0B, "q": 0x10, "p": 0x19, "a": 0x1E, "l": 0x26, "z": 0x2C, "m": 0x32, "f11": 0x57, "del": 0xE053} {
		if ps, err := keyPresses(key, ""); err != nil || ps[0].scan != scan {
			t.Errorf("%s: %v %v, want scan %#x", key, ps, err, scan)
		}
	}
	if _, err := keyPresses("nope", ""); err == nil {
		t.Error("an unknown key was taken")
	}
}
