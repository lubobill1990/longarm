//go:build windows

package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestPopupRect(t *testing.T) {
	fhd := rect{0, 0, 1920, 1080}
	for _, c := range []struct {
		name      string
		mon, work rect
		dpi       uint32
		want      application.Rect
	}{
		{"100%, taskbar at the bottom", fhd, rect{0, 0, 1920, 1032}, 96,
			application.Rect{X: 1920 - 460 - 8, Y: 1032 - 780 - 8, Width: 460, Height: 780}},
		{"150%: pixels scale", rect{0, 0, 2880, 1620}, rect{0, 0, 2880, 1548}, 144,
			application.Rect{X: 2880 - 690 - 12, Y: 1548 - 1170 - 12, Width: 690, Height: 1170}},
		{"taskbar at the top", fhd, rect{0, 48, 1920, 1080}, 96,
			application.Rect{X: 1920 - 460 - 8, Y: 48 + 8, Width: 460, Height: 780}},
		{"taskbar on the left", fhd, rect{60, 0, 1920, 1080}, 96,
			application.Rect{X: 60 + 8, Y: 1080 - 780 - 8, Width: 460, Height: 780}},
		{"a small screen: no taller than the work area", rect{0, 0, 1280, 720}, rect{0, 0, 1280, 672}, 120,
			application.Rect{X: 1280 - 575 - 10, Y: 10, Width: 575, Height: 672 - 20}},
		{"a second monitor on the left", rect{-1920, 0, 0, 1080}, rect{-1920, 0, 0, 1032}, 96,
			application.Rect{X: -460 - 8, Y: 1032 - 780 - 8, Width: 460, Height: 780}},
	} {
		if got := popupRect(c.mon, c.work, c.dpi); got != c.want {
			t.Errorf("%s: popupRect = %+v, want %+v", c.name, got, c.want)
		}
	}
}
