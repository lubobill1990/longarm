//go:build windows

package main

import (
	"math"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

// Placing the popup by the system tray from what Windows says now, not from
// Wails' screen cache: Wails converts window sizes between DIPs and pixels
// with the screens it read at the last WM_DISPLAYCHANGE, and a Remote
// Desktop session reconnected from a client with another resolution or
// scale can leave that cache (and a hidden window's size) at the old scale
// - the popup then comes up larger than the screen, its right side and
// bottom cut off by the screen's edge and the taskbar. Here the size and
// the position are pixels of the taskbar's monitor at its current DPI.

const (
	monitorDefaultPrimary = 1 // MONITOR_DEFAULTTOPRIMARY
	mdtEffectiveDPI       = 0 // MDT_EFFECTIVE_DPI
	popupOffset           = 8 // from the work area's edges, in DIPs
)

var (
	shcore                = windows.NewLazySystemDLL("shcore.dll")
	procFindWindowW       = user32.NewProc("FindWindowW")
	procMonitorFromWindow = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW   = user32.NewProc("GetMonitorInfoW")
	procGetDpiForMonitor  = shcore.NewProc("GetDpiForMonitor")
)

type rect struct{ left, top, right, bottom int32 }

type monitorInfo struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
}

// trayMonitor is the taskbar's monitor (the primary one when there is no
// taskbar): its whole area, its work area (without the taskbar) and DPI.
func trayMonitor() (mon, work rect, dpi uint32, ok bool) {
	cls, _ := windows.UTF16PtrFromString("Shell_TrayWnd")
	tb, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	hmon, _, _ := procMonitorFromWindow.Call(tb, monitorDefaultPrimary)
	if hmon == 0 {
		return rect{}, rect{}, 0, false
	}
	mi := monitorInfo{}
	mi.size = uint32(unsafe.Sizeof(mi))
	if r, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return rect{}, rect{}, 0, false
	}
	dpi = 96
	if procGetDpiForMonitor.Find() == nil {
		var x, y uint32
		if r, _, _ := procGetDpiForMonitor.Call(hmon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y))); r == 0 && x != 0 {
			dpi = x
		}
	}
	return mi.monitor, mi.work, dpi, true
}

// popupRect is the popup's place in pixels: its default size at dpi (no
// larger than the work area), in the work area's corner by the taskbar's
// tray - the right-hand one, at the top for a taskbar at the top.
func popupRect(mon, work rect, dpi uint32) application.Rect {
	scale := float64(dpi) / 96
	px := func(dip int) int { return int(math.Round(float64(dip) * scale)) }
	off := px(popupOffset)
	w, h := px(popupWidth), px(popupHeight)
	w = min(w, int(work.right-work.left)-2*off)
	h = min(h, int(work.bottom-work.top)-2*off)
	x := int(work.right) - w - off
	if work.left > mon.left { // a taskbar on the left
		x = int(work.left) + off
	}
	y := int(work.bottom) - h - off
	if work.top > mon.top { // a taskbar at the top
		y = int(work.top) + off
	}
	return application.Rect{X: x, Y: y, Width: w, Height: h}
}

// placePopup puts the popup by the tray at its default size; false: it
// could not (Wails' PositionWindow places it instead).
func placePopup(w *application.WebviewWindow) bool {
	mon, work, dpi, ok := trayMonitor()
	if !ok {
		return false
	}
	w.SetPhysicalBounds(popupRect(mon, work, dpi))
	return true
}
