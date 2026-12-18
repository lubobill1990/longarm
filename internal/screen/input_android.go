//go:build android

package screen

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

// androidInjector touches through a touchscreen it creates with uhid (the
// shell user may not write the phone's own input devices, but may create
// HID devices) and types with Android's input command (~40 ms a call),
// which injects as Android's virtual keyboard. (A uhid keyboard would be
// an external keyboard: attaching it changes the configuration, which
// restarts the app in front - and the phone hides its on-screen keyboard
// while it exists.) The mouse's right button is Back, the middle one Home;
// the wheel is a short swipe.
type androidInjector struct {
	touch *uhidDevice
	x, y  int // the pointer, in the display's pixels
	down  bool
	wheel [2]int
	mods  map[uint16]bool // modifier keys held (evdev codes)

	cmds    chan []string // input's arguments, in order
	errMu   sync.Mutex
	lastErr error
}

func newInjector() (Injector, error) {
	if why := available(); why != "" {
		return nil, errors.New(why)
	}
	touch, err := newUHID("Longarm touch", touchDescriptor)
	if err != nil {
		return nil, fmt.Errorf("the touch device: %w", err)
	}
	in := &androidInjector{touch: touch, mods: map[uint16]bool{}, cmds: make(chan []string, 256)}
	go in.run()
	return in, nil
}

// run runs the input commands one after the other.
func (in *androidInjector) run() {
	for args := range in.cmds {
		if out, err := exec.Command("input", args...).CombinedOutput(); err != nil {
			in.errMu.Lock()
			in.lastErr = fmt.Errorf("input %v: %v: %s", args, err, out)
			in.errMu.Unlock()
		}
	}
}

// input queues an input command; the error is the last command's that
// failed.
func (in *androidInjector) input(args ...string) error {
	in.errMu.Lock()
	err := in.lastErr
	in.lastErr = nil
	in.errMu.Unlock()
	select {
	case in.cmds <- args:
	default:
		return errors.New("input: too many keys waiting")
	}
	return err
}

// touchMax is the touchscreen's logical maximum on both axes: the display
// is 0..touchMax.
const touchMax = 32767

// touchDescriptor: a touchscreen of one finger (report 4: tip switch,
// contact ID, X, Y, contact count). The contact ID makes it the kernel's
// hid-multitouch's, which marks a touchscreen direct (INPUT_PROP_DIRECT):
// Android's touchscreen, not a touchpad moving a pointer. (A pen is no
// direct device before Linux 5.x.)
var touchDescriptor = []byte{
	0x05, 0x0D, // usage page: digitizer
	0x09, 0x04, // usage: touch screen
	0xA1, 0x01, // application collection
	0x85, 0x04, //   report 4
	0x09, 0x22, //   usage: finger
	0xA1, 0x02, //   logical collection
	0x09, 0x42, 0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x01, 0x81, 0x02, // tip switch
	0x95, 0x07, 0x81, 0x03, // padding
	0x09, 0x51, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02, // contact ID
	0x05, 0x01, 0x09, 0x30, 0x09, 0x31, 0x26, 0xFF, 0x7F, 0x75, 0x10, 0x95, 0x02, 0x81, 0x02, // X, Y
	0xC0,
	0x05, 0x0D, 0x09, 0x54, 0x25, 0x0A, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02, // contact count
	0xC0,
}

// natural turns display coordinates (the screen as it is turned now) into
// the panel's, and gives the panel's size: an external touchscreen covers
// the panel, unturned and at its own resolution. A display set smaller
// than the panel is shown on it scaled and centred.
func natural(d androidDisplay, x, y int) (nx, ny, nw, nh int) {
	x, y = min(max(x, 0), d.w-1), min(max(y, 0), d.h-1)
	lw, lh := d.w, d.h // the display, unturned
	if d.rot%2 == 1 {
		lw, lh = d.h, d.w
	}
	switch d.rot {
	case 1:
		nx, ny = lw-1-y, x
	case 2:
		nx, ny = lw-1-x, lh-1-y
	case 3:
		nx, ny = y, lh-1-x
	default:
		nx, ny = x, y
	}
	pw, ph := d.pw, d.ph
	if pw <= 0 || ph <= 0 || (pw == lw && ph == lh) {
		return nx, ny, lw, lh
	}
	s := min(float64(pw)/float64(lw), float64(ph)/float64(lh))
	ox, oy := (float64(pw)-float64(lw)*s)/2, (float64(ph)-float64(lh)*s)/2
	return int(float64(nx)*s + ox + 0.5), int(float64(ny)*s + oy + 0.5), pw, ph
}

// finger touches (down) or leaves the screen at display coordinates.
func (in *androidInjector) finger(down bool, x, y int) error {
	if !down && !in.down {
		return nil
	}
	in.down = down
	d, err := currentDisplay(time.Second)
	if err != nil {
		return err
	}
	nx, ny, nw, nh := natural(d, x, y)
	tx, ty := nx*touchMax/max(nw-1, 1), ny*touchMax/max(nh-1, 1)
	var tip byte
	if down {
		tip = 1
	}
	return in.touch.input([]byte{4, tip, 0, byte(tx), byte(tx >> 8), byte(ty), byte(ty >> 8), 1})
}

func (in *androidInjector) Move(x, y int) error {
	in.x, in.y = x, y
	if !in.down {
		return nil
	}
	return in.finger(true, x, y)
}

func (in *androidInjector) Button(button int, down bool) error {
	switch button {
	case ButtonLeft:
		return in.finger(down, in.x, in.y)
	case ButtonRight, ButtonMiddle:
		if !down {
			return nil
		}
		if button == ButtonRight {
			return in.input("keyevent", "4") // Back
		}
		return in.input("keyevent", "3") // Home
	}
	return fmt.Errorf("no mouse button %d", button)
}

// Key presses a key as it goes down (input has no separate up): with Ctrl,
// Alt or the Windows key held, the combination; with Shift, the character
// it types.
func (in *androidInjector) Key(scan uint16, down bool) error {
	ev := evdevFromSet1(scan)
	code := androidKeycode[ev]
	if code == 0 {
		return fmt.Errorf("no key for scan code %#x", scan)
	}
	if androidModifier(ev) {
		in.mods[ev] = down
		return nil
	}
	if !down {
		return nil
	}
	shift := in.mods[42] || in.mods[54]
	var combo []string
	for _, m := range []uint16{29, 97, 56, 100, 125, 126, 42, 54} { // Ctrl, Alt, Meta, Shift
		if in.mods[m] {
			combo = append(combo, strconv.Itoa(androidKeycode[m]))
		}
	}
	switch {
	case len(combo) > 0 && (!shift || len(combo) > 1):
		return in.input(append(append([]string{"keycombination"}, combo...), strconv.Itoa(code))...)
	case shift:
		if r := usShifted[ev]; r != 0 {
			return in.input("text", string(r))
		}
		return in.input("keycombination", "59", strconv.Itoa(code)) // Shift + the key
	}
	return in.input("keyevent", strconv.Itoa(code))
}

// Text types printable ASCII (input's text; Enter and Tab as keys).
func (in *androidInjector) Text(s string) error {
	run := []rune{}
	flush := func() error {
		if len(run) == 0 {
			return nil
		}
		t := string(run)
		run = run[:0]
		return in.input("text", t)
	}
	for _, r := range s {
		switch {
		case r >= ' ' && r <= '~':
			run = append(run, r)
		case r == '\n' || r == '\r' || r == '\t':
			if err := flush(); err != nil {
				return err
			}
			code := "66" // Enter
			if r == '\t' {
				code = "61"
			}
			if err := in.input("keyevent", code); err != nil {
				return err
			}
		default:
			flush()
			return fmt.Errorf("cannot type %q on an Android worker (ASCII only)", r)
		}
	}
	return flush()
}

func (in *androidInjector) SecureAttention() error { return ErrUnsupported }

func (in *androidInjector) Close() {
	if in.down {
		in.finger(false, in.x, in.y)
	}
	close(in.cmds)
	in.touch.close()
}

// Wheel swipes from the pointer, a notch about 1/12 of the screen.
func (in *androidInjector) Wheel(dx, dy int) error {
	if in.down {
		return nil
	}
	in.wheel[0] += dx
	in.wheel[1] += dy
	if in.wheel[0] > -120 && in.wheel[0] < 120 && in.wheel[1] > -120 && in.wheel[1] < 120 {
		return nil
	}
	d, err := currentDisplay(time.Second)
	if err != nil {
		return err
	}
	// The wheel up shows what is above: the finger moves down (and right
	// shows what is to the right: the finger moves left).
	mx, my := in.wheel[0]*d.w/12/120, in.wheel[1]*d.h/12/120
	in.wheel = [2]int{in.wheel[0] % 120, in.wheel[1] % 120}
	x0, y0 := in.x, in.y
	if err := in.finger(true, x0, y0); err != nil {
		return err
	}
	const steps = 6
	for i := 1; i <= steps; i++ {
		time.Sleep(8 * time.Millisecond)
		if err := in.finger(true, x0-mx*i/steps, y0+my*i/steps); err != nil {
			return err
		}
	}
	time.Sleep(60 * time.Millisecond) // hold the last point a moment: no fling
	return in.finger(false, x0-mx, y0+my)
}

// uhidDevice is a HID device made through /dev/uhid (linux/uhid.h); it
// goes when the file closes.
type uhidDevice struct{ f *os.File }

const (
	uhidDestroy = 1
	uhidCreate2 = 11
	uhidInput2  = 12
	uhidSize    = 4 + 4376 // struct uhid_event: type and its largest member, create2_req
)

func newUHID(name string, descriptor []byte) (*uhidDevice, error) {
	f, err := os.OpenFile("/dev/uhid", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	d := &uhidDevice{f: f}
	c := make([]byte, 4376)
	copy(c, name)
	copy(c[128:], "longarm")
	off := 128 + 64 + 64
	binary.LittleEndian.PutUint16(c[off:], uint16(len(descriptor)))
	binary.LittleEndian.PutUint16(c[off+2:], 0x03)   // BUS_USB
	binary.LittleEndian.PutUint32(c[off+4:], 0x1209) // pid.codes' vendor
	binary.LittleEndian.PutUint32(c[off+8:], 0x0001)
	copy(c[off+20:], descriptor)
	if err := d.send(uhidCreate2, c); err != nil {
		f.Close()
		return nil, err
	}
	// Android opens the new device: reports before that are lost.
	time.Sleep(200 * time.Millisecond)
	return d, nil
}

func (d *uhidDevice) send(typ uint32, body []byte) error {
	b := make([]byte, uhidSize)
	binary.LittleEndian.PutUint32(b, typ)
	copy(b[4:], body)
	_, err := d.f.Write(b)
	return err
}

func (d *uhidDevice) input(r []byte) error {
	body := make([]byte, 2+len(r))
	binary.LittleEndian.PutUint16(body, uint16(len(r)))
	copy(body[2:], r)
	return d.send(uhidInput2, body)
}

func (d *uhidDevice) close() {
	d.send(uhidDestroy, nil)
	d.f.Close()
}
