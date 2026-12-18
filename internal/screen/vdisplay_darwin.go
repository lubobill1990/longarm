//go:build darwin

package screen

import (
	"errors"
	"fmt"
	"sync"

	"github.com/ebitengine/purego/objc"
)

// A virtual display of this Mac (internal/vdisplay): CoreGraphics' own
// CGVirtualDisplay - what Sidecar and AirPlay to a TV use. It is not in
// the public SDK headers (the classes are there since macOS 11: the same
// calls as BetterDisplay's and Chromium's remoting). It exists while the
// object does: this process (the desktop agent) keeps it, releasing it
// takes the display away (its windows move to another display).

var macVD struct {
	mu      sync.Mutex
	display objc.ID // the CGVirtualDisplay (retained)
	queue   uintptr
	id      uint32
	w, h    int
}

// macVDClasses: the classes CGVirtualDisplay needs.
var macVDClasses = []string{"CGVirtualDisplay", "CGVirtualDisplayDescriptor", "CGVirtualDisplaySettings", "CGVirtualDisplayMode"}

// MacVirtualDisplaySupported: this macOS has CGVirtualDisplay.
func MacVirtualDisplaySupported() bool {
	if macLoad() != nil {
		return false
	}
	for _, c := range macVDClasses {
		if class(c) == 0 {
			return false
		}
	}
	return true
}

// MacVirtualDisplayOn makes the virtual display (or gives the one on
// another size) of w×h pixels; its display ID.
func MacVirtualDisplayOn(w, h int) (uint32, error) {
	if !MacVirtualDisplaySupported() {
		return 0, errors.New("this macOS has no virtual displays (CGVirtualDisplay)")
	}
	macVD.mu.Lock()
	defer macVD.mu.Unlock()
	var err error
	withPool(func() {
		if macVD.display == 0 {
			err = macVDCreateLocked(w, h)
		}
		if err == nil {
			err = macVDModeLocked(w, h)
		}
	})
	if err != nil {
		return 0, err
	}
	return macVD.id, nil
}

// macVDCreateLocked makes the display, room for w×h (a larger mode later
// needs a new one: maxPixels are the descriptor's).
func macVDCreateLocked(w, h int) error {
	if macVD.queue == 0 {
		macVD.queue = dispatchQueueCreate("longarm.vdisplay\x00", 0)
	}
	d := send(send(class("CGVirtualDisplayDescriptor"), "alloc"), "init")
	if d == 0 {
		return errors.New("CGVirtualDisplayDescriptor")
	}
	defer send(d, "release")
	send(d, "setQueue:", macVD.queue)
	send(d, "setName:", nsString("Longarm"))
	// room for the size turned too (a phone held sideways)
	mw, mh := max(w, h), max(w, h)
	send(d, "setMaxPixelsWide:", uint32(mw))
	send(d, "setMaxPixelsHigh:", uint32(mh))
	// a 24" panel's pixels, about 96 per inch: no HiDPI scaling
	send(d, "setSizeInMillimeters:", cgSize{W: float64(w) * 25.4 / 96, H: float64(h) * 25.4 / 96})
	send(d, "setVendorID:", uint32(0x4C4E)) // "LN"
	send(d, "setProductID:", uint32(0x0001))
	send(d, "setSerialNum:", uint32(0x0001))
	v := send(send(class("CGVirtualDisplay"), "alloc"), "initWithDescriptor:", d)
	if v == 0 {
		return errors.New("macOS refused the virtual display (CGVirtualDisplay initWithDescriptor:)")
	}
	macVD.display = v
	macVD.id = sendT[uint32](v, "displayID")
	return nil
}

// macVDModeLocked gives the display its one mode, w×h at 60 Hz; a mode
// past the room the display was made with makes it anew.
func macVDModeLocked(w, h int) error {
	if w == macVD.w && h == macVD.h {
		return nil
	}
	s := send(send(class("CGVirtualDisplaySettings"), "alloc"), "init")
	defer send(s, "release")
	send(s, "setHiDPI:", uint32(0))
	m := send(send(class("CGVirtualDisplayMode"), "alloc"), "initWithWidth:height:refreshRate:", uint32(w), uint32(h), float64(60))
	defer send(m, "release")
	send(s, "setModes:", send(class("NSArray"), "arrayWithObject:", m))
	if !sendT[bool](macVD.display, "applySettings:", s) {
		// past its room (maxPixels): a new display of the size
		macVDReleaseLocked()
		if err := macVDCreateLocked(w, h); err != nil {
			return err
		}
		if !sendT[bool](macVD.display, "applySettings:", s) {
			return fmt.Errorf("macOS refused a %dx%d virtual display", w, h)
		}
	}
	macVD.w, macVD.h = w, h
	return nil
}

func macVDReleaseLocked() {
	if macVD.display != 0 {
		send(macVD.display, "release")
	}
	macVD.display, macVD.id, macVD.w, macVD.h = 0, 0, 0, 0
}

// MacVirtualDisplayOff takes the virtual display away.
func MacVirtualDisplayOff() {
	macVD.mu.Lock()
	defer macVD.mu.Unlock()
	withPool(macVDReleaseLocked)
}

// MacVirtualDisplayID is the virtual display's ID (0: none).
func MacVirtualDisplayID() uint32 {
	macVD.mu.Lock()
	defer macVD.mu.Unlock()
	return macVD.id
}

// MacHeadless: no display is online but the virtual one (a Mac mini
// without a monitor; a MacBook with its lid closed and none attached).
func MacHeadless() bool {
	if macLoad() != nil {
		return false
	}
	var ids [32]uint32
	var n uint32
	if cgGetOnlineDisplayList(uint32(len(ids)), &ids[0], &n) != 0 {
		return false
	}
	vd := MacVirtualDisplayID()
	for _, id := range ids[:n] {
		if id != vd {
			return false
		}
	}
	return true
}

// MacDisplayName is the name Displays gives the display id.
func MacDisplayName(id uint32) string { return fmt.Sprintf("display %d", id) }
