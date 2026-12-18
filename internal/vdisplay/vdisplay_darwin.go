//go:build darwin

package vdisplay

import "longarm/internal/screen"

// macOS: CGVirtualDisplay (screen/vdisplay_darwin.go), kept by the desktop
// agent - the signed-in user's process that serves the remote desktop. No
// driver to install; its windows move to another display when it goes.

func supported() bool { return screen.MacVirtualDisplaySupported() }

func enable(m Mode) (string, error) {
	m = clamp(m)
	id, err := screen.MacVirtualDisplayOn(m.W, m.H)
	if err != nil {
		return "", err
	}
	return screen.MacDisplayName(id), nil
}

func resize(m Mode) (string, error) { return enable(m) }

func disable() error {
	screen.MacVirtualDisplayOff()
	return nil
}

func remove() error { return disable() }

func attached() string {
	if id := screen.MacVirtualDisplayID(); id != 0 {
		return screen.MacDisplayName(id)
	}
	return ""
}

func headless() bool { return screen.MacHeadless() }

func persistent() bool { return false }

func sole(bool) error { return nil } // alone, it is the main display
