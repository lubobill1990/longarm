//go:build windows

package screen

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetUserObjectInformationW = modUser32.NewProc("GetUserObjectInformationW")

// SecureDesktop: the desktop that gets input now is not the user's
// (Default) - Winlogon: the lock and sign-in screens, Ctrl+Alt+Del, a UAC
// prompt. Windows draws its sign-in box only on the primary display there
// (the others show the background). False when it can't be told.
func SecureDesktop() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, 0x0001 /* DESKTOP_READOBJECTS */)
	if h == 0 {
		// not even readable: a desktop this process may not open (Winlogon
		// without SYSTEM)
		return true
	}
	defer procCloseDesktop.Call(h)
	var name [64]uint16
	var n uint32
	const uoiName = 2
	if r, _, _ := procGetUserObjectInformationW.Call(h, uoiName, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2), uintptr(unsafe.Pointer(&n))); r == 0 {
		return false
	}
	return windows.UTF16ToString(name[:]) != "Default"
}

// PrimaryDisplay is the index (Displays, Open) of the primary display - the
// one at the virtual desktop's origin; -1 when there is none.
func PrimaryDisplay() int {
	ds, err := Displays()
	if err != nil {
		return -1
	}
	for _, d := range ds {
		if d.X == 0 && d.Y == 0 {
			return d.Index
		}
	}
	return -1
}
