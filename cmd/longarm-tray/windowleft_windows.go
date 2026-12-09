//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procIsWindow = windows.NewLazySystemDLL("user32.dll").NewProc("IsWindow")

// windowLeft: the native window (an HWND) still exists.
func windowLeft(native unsafe.Pointer) bool {
	r, _, _ := procIsWindow.Call(uintptr(native))
	return r != 0
}
