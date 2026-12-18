//go:build windows

package screen

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"longarm/internal/rdesk/quality"
)

// The viewer's Actions: what the phone's Actions has, as a panel that
// slides out on the right of the picture - the title bar's Actions button
// opens it, the button again or a click on the picture closes it. Big
// buttons (Disconnect, full screen, the next screen, Ctrl+Alt+Del), then
// what the worker can: the picture's quality, its screens and a virtual
// display, its Windows sessions, privacy and lock on leave, sound and
// microphone, and Windows' own shortcuts. Like the bar it never takes the
// keyboard (WS_EX_NOACTIVATE): keys keep going to the worker.

var (
	procRoundRect        = modGDI32.NewProc("RoundRect")
	procGetStockObject   = modGDI32.NewProc("GetStockObject")
	procIsZoomed         = modUser32.NewProc("IsZoomed")
	procTrackMouseEvent  = modUser32.NewProc("TrackMouseEvent")
	procCreateCompatDC   = modGDI32.NewProc("CreateCompatibleDC")
	procCreateCompatBmp  = modGDI32.NewProc("CreateCompatibleBitmap")
	procBitBlt           = modGDI32.NewProc("BitBlt")
	procDeleteDC         = modGDI32.NewProc("DeleteDC")
	procCreateDIBSection = modGDI32.NewProc("CreateDIBSection") // panel_windows_test.go
	procDwmSetWindowAtt  = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

const (
	panelW     = 344 // at 96 DPI
	panelPad   = 16
	panelRowH  = 34
	panelTileH = 66
	panelSlide = 160 * time.Millisecond

	wmNCCalcSize = 0x0083
	wmNCHitTest  = 0x0084
	wmMouseLeave = 0x02A3
	htTransp     = ^uintptr(0) // HTTRANSPARENT (-1)
)

// More glyphs (Segoe MDL2 Assets).
const (
	glyphMore      = string(rune(0xE712))
	glyphCheck     = string(rune(0xE73E))
	glyphNext      = string(rune(0xE72A)) // Forward
	glyphKeyboard  = string(rune(0xE765))
	glyphDisconnct = string(rune(0xE7E8)) // PowerButton
)

const (
	itemSection = iota
	itemCard
	itemRow
	itemToggle
	itemTile
	itemChip
	itemKey
	itemNote
)

// panelItem is one thing in the panel: a section's heading, a card (the
// rows after it lie on it), a row (on: the one chosen), a toggle, a big
// button, a chip, a shortcut's key, a line of text.
type panelItem struct {
	kind   int
	label  string
	detail string
	glyph  string
	on     bool
	danger bool
	sep    bool // a row after another on its card: a hairline above
	r      rect // in the content (before scrolling)
	do     func()
}

type panel struct {
	owner   *Window
	hwnd    uintptr
	open    bool
	items   []panelItem
	hover   int
	scroll  int32
	content int32 // the content's height
	opened  time.Time
	fonts   struct{ text, small, head, icons, big uintptr }
	fontDPI uint32
}

var thePanel *panel

func (p *panel) scale() float64 {
	dpi, _, _ := procGetDpiForWindow.Call(uintptr(p.owner.HWND))
	if dpi == 0 {
		dpi = 96
	}
	return float64(dpi) / 96
}

func (p *panel) px(n float64) int32 { return int32(n * p.scale()) }

func newPanel(owner *Window) *panel {
	if thePanel != nil {
		return thePanel
	}
	p := &panel{owner: owner, hover: -1}
	cls, _ := windows.UTF16PtrFromString("LongarmDesktopActions")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	wc := wndClassEx{WndProc: windows.NewCallback(panelProc), Cursor: cursor, ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	p.hwnd, _, _ = procCreateWindowExW.Call(wsExToolWin|wsExNoActive, uintptr(unsafe.Pointer(cls)), 0, wsPopup,
		0, 0, 10, 10, uintptr(owner.HWND), 0, 0, 0)
	thePanel = p
	return p
}

// panelOpen: whether the Actions panel shows.
func panelOpen() bool { return thePanel != nil && thePanel.open }

func (p *panel) toggle() {
	if p.open {
		p.close()
		return
	}
	p.open, p.scroll, p.hover = true, 0, -1
	p.opened = time.Now()
	p.place()
	procSetTimer.Call(p.hwnd, 2, 10, 0) // the slide
}

func (p *panel) close() {
	if !p.open {
		return
	}
	p.open = false
	procKillTimer.Call(p.hwnd, 2)
	procShowWindow.Call(p.hwnd, swHide)
	if theBar != nil {
		theBar.layout()
		procInvalidateRect.Call(theBar.hwnd, 0, 0)
	}
}

// place puts the panel on the right of the client area, below the title
// bar; while it slides in only its left part shows.
func (p *panel) place() {
	if !p.open {
		return
	}
	var r rect
	procGetClientRect.Call(uintptr(p.owner.HWND), uintptr(unsafe.Pointer(&r)))
	var tl point
	procClientToScreen.Call(uintptr(p.owner.HWND), uintptr(unsafe.Pointer(&tl)))
	top := int32(0)
	if theBar != nil {
		top = theBar.height()
	}
	full := min(p.px(panelW), r.Right)
	t := min(float64(time.Since(p.opened))/float64(panelSlide), 1)
	w := max(int32(float64(full)*(1-(1-t)*(1-t)*(1-t))), 1) // eased out
	if t >= 1 {
		procKillTimer.Call(p.hwnd, 2)
	}
	const swpNoActivate, swpShowWindow = 0x0010, 0x0040
	procSetWindowPos.Call(p.hwnd, 0, uintptr(tl.X+r.Right-w), uintptr(tl.Y+top), uintptr(w), uintptr(r.Bottom-top), swpNoActivate|swpShowWindow)
	p.layout()
	procInvalidateRect.Call(p.hwnd, 0, 0)
}

// layout decides what the panel shows, from the Chrome: big buttons, then
// cards as the phone's settings - rows a hairline apart, the quality as a
// row of chips, the shortcuts as a grid of keys.
func (p *panel) layout() {
	w := p.owner
	c := w.Chrome
	if c == nil {
		c = &Chrome{}
	}
	// as wide as it is (a narrow viewer clamps it): nothing laid out past its edge
	pad, W := p.px(panelPad), p.px(panelW)
	var cr rect
	if procGetClientRect.Call(uintptr(w.HWND), uintptr(unsafe.Pointer(&cr))); cr.Right > 0 {
		W = min(W, cr.Right)
	}
	y := pad
	var items []panelItem
	add := func(it panelItem, x0, x1, h int32) {
		it.r = rect{x0, y, x1, y + h}
		items = append(items, it)
	}
	section := func(s string) {
		y += p.px(14)
		add(panelItem{kind: itemSection, label: s}, pad+p.px(4), W-pad, p.px(22))
		y += p.px(22)
	}
	// a card: its rows a hairline apart
	card := -1
	cardStart := func() {
		card = len(items)
		add(panelItem{kind: itemCard}, pad, W-pad, 0)
	}
	cardEnd := func() {
		items[card].r.Bottom = y
		card = -1
	}
	first := true
	row := func(it panelItem, h float64) {
		if card < 0 {
			cardStart()
			first = true
		}
		it.sep = !first
		first = false
		add(it, pad, W-pad, p.px(h))
		y += p.px(h)
	}
	can := func(s string) bool { return c.Can[s] }

	// The big buttons, four in a row.
	var tiles []panelItem
	tiles = append(tiles, panelItem{kind: itemTile, label: "Disconnect", glyph: glyphDisconnct, danger: true, do: w.Close})
	if w.fullscreen {
		tiles = append(tiles, panelItem{kind: itemTile, label: "Window", glyph: glyphWindow, do: w.ToggleFullscreen})
	} else {
		tiles = append(tiles, panelItem{kind: itemTile, label: "Full screen", glyph: glyphFullscreen, do: w.ToggleFullscreen})
	}
	if n := len(c.Displays); n > 1 && c.SwitchDisplay != nil {
		tiles = append(tiles, panelItem{kind: itemTile, label: "Next screen", glyph: glyphNext, do: func() { c.SwitchDisplay((c.Display + 1) % n) }})
	}
	if w.OnSAS != nil {
		tiles = append(tiles, panelItem{kind: itemTile, label: "Ctrl+Alt+Del", glyph: glyphKeyboard, do: w.OnSAS})
	}
	gap := p.px(8)
	tw := (W - 2*pad - 3*gap) / 4
	for i, t := range tiles {
		x := pad + int32(i)*(tw+gap)
		add(t, x, x+tw, p.px(panelTileH))
	}
	y += p.px(panelTileH)

	if can("quality") && c.SetQuality != nil {
		section("Picture")
		presets := quality.Presets()
		cw := (W - 2*pad - int32(len(presets)-1)*p.px(4)) / int32(len(presets))
		detail := "the computer's full size"
		for i, q := range presets {
			name, what := splitLabel(quality.Label(q))
			on := q == c.Quality || c.Quality == "" && q == "high"
			if on {
				detail = what
				if q == quality.Auto && c.QualityLevel != "" {
					detail = "follows the connection - now " + c.QualityLevel
				}
			}
			x := pad + int32(i)*(cw+p.px(4))
			add(panelItem{kind: itemChip, label: name, on: on, do: func() {
				if q != c.Quality {
					c.SetQuality(q)
				}
			}}, x, x+cw, p.px(30))
		}
		y += p.px(30)
		add(panelItem{kind: itemNote, label: detail}, pad+p.px(4), W-pad, p.px(24))
		y += p.px(24)
	}
	if len(c.Displays) > 1 || can("virtual_display") {
		section("Screen")
		for i, d := range c.Displays {
			row(panelItem{kind: itemRow, label: fmt.Sprintf("Display %d", i+1), detail: fmt.Sprintf("%d×%d", d.W, d.H), on: i == c.Display, do: func() {
				if i != c.Display && c.SwitchDisplay != nil {
					c.SwitchDisplay(i)
				}
			}}, 40)
		}
		if can("virtual_display") && c.SetVirtualDisplay != nil {
			sw, sh := w.screenSize()
			on := c.On["virtual_display"]
			row(panelItem{kind: itemToggle, label: "Virtual display", detail: fmt.Sprintf("%d×%d, this screen's size", sw, sh), on: on, do: func() {
				if on {
					c.SetVirtualDisplay(false, 0, 0)
				} else {
					c.SetVirtualDisplay(true, sw, sh)
				}
			}}, 52)
		}
		cardEnd()
	}
	if can("sessions") && len(c.Sessions) > 1 && c.SwitchSession != nil {
		section("Windows sessions")
		for _, s := range c.Sessions {
			row(panelItem{kind: itemRow, label: sessionLabel(s), on: s.Console, do: func() { w.switchSession(s) }}, 40)
		}
		cardEnd()
	}
	opt := func(name, label, detail string) {
		if can(name) && c.SetOption != nil {
			on := c.On[name]
			// the worker answers with what is in force (Refresh)
			row(panelItem{kind: itemToggle, label: label, detail: detail, on: on, do: func() { c.SetOption(name, !on) }}, 52)
		}
	}
	if can("privacy") || can("lock_on_leave") || can("screen_off") {
		section("Security")
		opt("screen_off", "Turn off its screen", "its monitors go to standby; you see a display of your size")
		opt("privacy", "Privacy mode", "the computer's own screen shows black")
		opt("lock_on_leave", "Lock when you leave", "it locks when you disconnect")
		cardEnd()
	}
	if can("sound") || can("microphone") {
		section("Sound")
		opt("sound", "Sound", "the computer's sound plays here")
		opt("microphone", "Microphone", "yours is the computer's")
		cardEnd()
	}
	// Windows' shortcuts (a Windows worker: it can privacy mode), two by two
	if w.OnKey != nil && can("privacy") {
		section("Shortcuts")
		const ctrl, shift, alt, win, esc, tab = 0x1D, 0x2A, 0x38, 0xE05B, 0x01, 0x0F
		type key struct {
			label, keys string
			do          func()
		}
		press := func(scans ...uint16) func() { return func() { w.press(scans...) } }
		keys := []key{{"Task Manager", "Ctrl+Shift+Esc", press(ctrl, shift, esc)}}
		if can("lock") && c.Lock != nil {
			keys = append(keys, key{"Lock", "Win+L", func() {
				if w.ask("Lock " + w.Name + "?") {
					c.Lock()
				}
			}})
		}
		keys = append(keys,
			key{"Desktop", "Win+D", press(win, 0x20)},
			key{"All windows", "Win+Tab", press(win, tab)},
			key{"File Explorer", "Win+E", press(win, 0x12)},
			key{"Run", "Win+R", press(win, 0x13)},
			key{"Settings", "Win+I", press(win, 0x17)},
			key{"Switch app", "Alt+Tab", press(alt, tab)},
		)
		kw, kh := (W-2*pad-gap)/2, p.px(48)
		for i, k := range keys {
			x := pad + int32(i%2)*(kw+gap)
			add(panelItem{kind: itemKey, label: k.label, detail: k.keys, do: k.do}, x, x+kw, kh)
			if i%2 == 1 || i == len(keys)-1 {
				y += kh + gap
			}
		}
		y -= gap
	}
	if c.Security != nil {
		y += p.px(10)
		add(panelItem{kind: itemNote, label: c.Security()}, pad+p.px(4), W-pad, p.px(24))
		y += p.px(24)
	}
	p.items, p.content = items, y+pad
	p.scrollBy(0)
}

// splitLabel: "Low bandwidth (720p, 15 fps, 1 Mbit/s)" → "Low", "720p, 15 fps, 1 Mbit/s".
func splitLabel(s string) (string, string) {
	name, what := s, ""
	for i := 0; i < len(s); i++ {
		if s[i] == '(' {
			name, what = s[:i], s[i+1:]
			if n := len(what); n > 0 && what[n-1] == ')' {
				what = what[:n-1]
			}
			break
		}
	}
	for i := 0; i < len(name); i++ { // the first word: a chip is narrow
		if name[i] == ' ' {
			name = name[:i]
			break
		}
	}
	return name, what
}

func (p *panel) height() int32 {
	var r rect
	procGetClientRect.Call(p.hwnd, uintptr(unsafe.Pointer(&r)))
	return r.Bottom
}

func (p *panel) scrollBy(d int32) {
	p.scroll = max(0, min(p.scroll+d, p.content-p.height()))
}

func (p *panel) loadFonts() {
	dpi, _, _ := procGetDpiForWindow.Call(uintptr(p.owner.HWND))
	if p.fonts.text != 0 && uint32(dpi) == p.fontDPI {
		return
	}
	for _, f := range []uintptr{p.fonts.text, p.fonts.small, p.fonts.head, p.fonts.icons, p.fonts.big} {
		if f != 0 {
			procDeleteObject.Call(f)
		}
	}
	p.fontDPI = uint32(dpi)
	s := p.scale()
	face := func(name string, px float64, weight uintptr) uintptr {
		n, _ := windows.UTF16PtrFromString(name)
		f, _, _ := procCreateFontW.Call(uintptr(int32(-px*s)), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(n)))
		return f
	}
	p.fonts.text = face("Segoe UI", 13.5, 400)
	p.fonts.small = face("Segoe UI", 11.5, 400)
	p.fonts.head = face("Segoe UI", 11.5, 600)
	p.fonts.icons = face("Segoe MDL2 Assets", 12, 400)
	p.fonts.big = face("Segoe MDL2 Assets", 18, 400)
}

// The panel's colours (BGR), the phone's dark Actions: a near-black sheet,
// cards a step lighter, teal for what is on.
const (
	pnBack    = 0x141414
	pnCard    = 0x262624
	pnHover   = 0x333331
	pnLine    = 0x383836
	pnText    = 0xF2F2F2
	pnMuted   = 0x9A9A96
	pnTeal    = 0x8EAA2E // #2EAA8E
	pnTealDim = 0x5C6E1F
	pnRed     = 0x5A5AFF
)

// paint draws in a bitmap first, then shows it at once: no flicker while
// it scrolls or slides.
func (p *panel) paint() {
	var ps paintStruct
	wdc, _, _ := procBeginPaint.Call(p.hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(p.hwnd, uintptr(unsafe.Pointer(&ps)))
	var r rect
	procGetClientRect.Call(p.hwnd, uintptr(unsafe.Pointer(&r)))
	dc, _, _ := procCreateCompatDC.Call(wdc)
	defer procDeleteDC.Call(dc)
	bmp, _, _ := procCreateCompatBmp.Call(wdc, uintptr(r.Right), uintptr(r.Bottom))
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(dc, bmp)
	p.draw(dc, r)
	const srcCopy = 0x00CC0020
	procBitBlt.Call(wdc, 0, 0, uintptr(r.Right), uintptr(r.Bottom), dc, 0, 0, srcCopy)
	procSelectObject.Call(dc, old)
}

// draw draws the panel on dc, r its size.
func (p *panel) draw(dc uintptr, r rect) {
	p.loadFonts()
	fill := func(r rect, rgb uint32) {
		br, _, _ := procCreateSolidBrush.Call(uintptr(rgb))
		procFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), br)
		procDeleteObject.Call(br)
	}
	round := func(r rect, rgb uint32, radius int32) {
		br, _, _ := procCreateSolidBrush.Call(uintptr(rgb))
		old, _, _ := procSelectObject.Call(dc, br)
		nullPen, _, _ := procGetStockObject.Call(8) // NULL_PEN
		oldPen, _, _ := procSelectObject.Call(dc, nullPen)
		procRoundRect.Call(dc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right+1), uintptr(r.Bottom+1), uintptr(radius), uintptr(radius))
		procSelectObject.Call(dc, oldPen)
		procSelectObject.Call(dc, old)
		procDeleteObject.Call(br)
	}
	text := func(s string, r rect, font uintptr, color uint32, flags uintptr) {
		if s == "" {
			return
		}
		u, _ := windows.UTF16FromString(s)
		procSelectObject.Call(dc, font)
		procSetTextColor.Call(dc, uintptr(color))
		procDrawTextW.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), flags)
	}
	const dtCenter, dtVCenter, dtSingle, dtRight, dtEllipsis, dtBottom = 0x1, 0x4, 0x20, 0x2, 0x8000, 0x8
	fill(rect{0, 0, p.px(panelW), r.Bottom}, pnBack)
	procSetBkMode.Call(dc, 1)
	in := p.px(14)
	for i, it := range p.items {
		b := it.r
		b.Top -= p.scroll
		b.Bottom -= p.scroll
		if b.Bottom < 0 || b.Top > r.Bottom {
			continue
		}
		hover := i == p.hover && it.do != nil
		switch it.kind {
		case itemSection:
			text(it.label, b, p.fonts.head, pnMuted, dtSingle|dtBottom)
		case itemCard:
			round(b, pnCard, p.px(14))
		case itemTile:
			bg := uint32(pnCard)
			if hover {
				bg = pnHover
			}
			round(b, bg, p.px(14))
			color := uint32(pnText)
			if it.danger {
				color = pnRed
			}
			text(it.glyph, rect{b.Left, b.Top + p.px(10), b.Right, b.Top + p.px(36)}, p.fonts.big, color, dtCenter|dtVCenter|dtSingle)
			text(it.label, rect{b.Left + p.px(2), b.Top + p.px(38), b.Right - p.px(2), b.Bottom - p.px(6)}, p.fonts.small, color, dtCenter|dtVCenter|dtSingle|dtEllipsis)
		case itemChip:
			bg, color := uint32(pnCard), uint32(pnText)
			switch {
			case it.on:
				bg = pnTealDim
			case hover:
				bg = pnHover
			}
			round(b, bg, p.px(10))
			text(it.label, b, p.fonts.small, color, dtCenter|dtVCenter|dtSingle|dtEllipsis)
		case itemKey:
			bg := uint32(pnCard)
			if hover {
				bg = pnHover
			}
			round(b, bg, p.px(12))
			mid := b.Top + (b.Bottom-b.Top)/2
			text(it.label, rect{b.Left + in, b.Top, b.Right - p.px(6), mid + p.px(2)}, p.fonts.text, pnText, dtSingle|dtBottom|dtEllipsis)
			text(it.detail, rect{b.Left + in, mid + p.px(2), b.Right - p.px(6), b.Bottom}, p.fonts.small, pnMuted, dtSingle|dtEllipsis)
		case itemRow, itemToggle:
			if hover {
				round(rect{b.Left + p.px(4), b.Top + p.px(3), b.Right - p.px(4), b.Bottom - p.px(3)}, pnHover, p.px(10))
			}
			if it.sep {
				fill(rect{b.Left + in, b.Top, b.Right, b.Top + max(1, p.px(1))}, pnLine)
			}
			right := b.Right - in
			switch {
			case it.kind == itemToggle:
				// a switch: a pill, the knob right when on
				sw, sh := p.px(40), p.px(24)
				pr := rect{right - sw, b.Top + (b.Bottom-b.Top-sh)/2, right, 0}
				pr.Bottom = pr.Top + sh
				bg := uint32(0x4A4A48)
				if it.on {
					bg = pnTeal
				}
				round(pr, bg, sh)
				k := sh - p.px(6)
				kx := pr.Left + p.px(3)
				if it.on {
					kx = pr.Right - p.px(3) - k
				}
				round(rect{kx, pr.Top + p.px(3), kx + k, pr.Top + p.px(3) + k}, 0xFFFFFF, k)
				right = pr.Left - in
			case it.on:
				text(glyphCheck, rect{right - p.px(16), b.Top, right, b.Bottom}, p.fonts.icons, pnTeal, dtRight|dtVCenter|dtSingle)
				right -= p.px(24)
			}
			label := rect{b.Left + in, b.Top, right, b.Bottom}
			if it.kind == itemToggle && it.detail != "" {
				// the label, what it does under it
				mid := b.Top + (b.Bottom-b.Top)/2
				text(it.label, rect{label.Left, b.Top, label.Right, mid + p.px(1)}, p.fonts.text, pnText, dtSingle|dtBottom|dtEllipsis)
				text(it.detail, rect{label.Left, mid + p.px(2), label.Right, b.Bottom}, p.fonts.small, pnMuted, dtSingle|dtEllipsis)
				continue
			}
			text(it.detail, rect{label.Left, b.Top, right, b.Bottom}, p.fonts.small, pnMuted, dtRight|dtVCenter|dtSingle)
			text(it.label, label, p.fonts.text, pnText, dtVCenter|dtSingle|dtEllipsis)
		case itemNote:
			text(it.label, b, p.fonts.small, pnMuted, dtVCenter|dtSingle|dtEllipsis)
		}
	}
}

func (p *panel) hit(x, y int32) int {
	y += p.scroll
	for i, it := range p.items {
		if it.do != nil && x >= it.r.Left && x < it.r.Right && y >= it.r.Top && y < it.r.Bottom {
			return i
		}
	}
	return -1
}

func (p *panel) click(i int) {
	if i < 0 || i >= len(p.items) {
		return
	}
	do := p.items[i].do
	do()
	if p.open {
		p.layout()
		procInvalidateRect.Call(p.hwnd, 0, 0)
	}
}

// wheel: the panel scrolls (the wheel over it, wherever it was sent).
func (p *panel) wheel(d int) {
	p.scrollBy(int32(-d) * p.px(panelRowH) / 40)
	procInvalidateRect.Call(p.hwnd, 0, 0)
}

// over: whether the screen point is on the open panel.
func (p *panel) over(x, y int32) bool {
	if !p.open {
		return false
	}
	var r rect
	procGetWindowRect.Call(p.hwnd, uintptr(unsafe.Pointer(&r)))
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

// press presses keys together and lets them go the other way round (a
// shortcut: modifiers first).
func (w *Window) press(scans ...uint16) {
	if w.OnKey == nil {
		return
	}
	for _, s := range scans {
		w.OnKey(s, true)
	}
	for i := len(scans) - 1; i >= 0; i-- {
		w.OnKey(scans[i], false)
	}
}

// ask asks a yes / no question over the viewer.
func (w *Window) ask(q string) bool {
	text, _ := windows.UTF16PtrFromString(q)
	title, _ := windows.UTF16PtrFromString("Longarm")
	const mbYesNo, mbIconQuestion, idYes = 0x4, 0x20, 6
	r, _, _ := procMessageBoxW.Call(uintptr(w.HWND), uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), mbYesNo|mbIconQuestion)
	return r == idYes
}

// switchSession shows another Windows session; one in use over Remote
// Desktop would lose that connection: asked first.
func (w *Window) switchSession(s Session) {
	c := w.Chrome
	if c == nil || c.SwitchSession == nil || s.Console {
		return
	}
	if s.State == "active" && !w.ask(fmt.Sprintf("%s is in use over Remote Desktop (%s): showing it here disconnects that window. Show it?", s.User, s.Station)) {
		return
	}
	c.SwitchSession(s.ID)
}

// screenSize: the monitor the viewer is on, in physical pixels (what a
// virtual display should be to fill it in full screen).
func (w *Window) screenSize() (int, int) {
	mon, _, _ := procMonitorFromWindow.Call(uintptr(w.HWND), 2 /* MONITOR_DEFAULTTONEAREST */)
	mi := monitorInfo{}
	mi.Size = uint32(unsafe.Sizeof(mi))
	procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
	return int(mi.Monitor.Right - mi.Monitor.Left), int(mi.Monitor.Bottom - mi.Monitor.Top)
}

func panelProc(hwnd, message, wParam, lParam uintptr) uintptr {
	p := thePanel
	if p != nil && hwnd == p.hwnd {
		switch message {
		case wmPaint:
			p.paint()
			return 0
		case wmEraseBkgnd:
			return 1
		case wmTimer:
			p.place()
			return 0
		case wmMouseMove:
			x, y := lparamXY(lParam)
			if h := p.hit(int32(x), int32(y)); h != p.hover {
				p.hover = h
				procInvalidateRect.Call(p.hwnd, 0, 0)
			}
			const tmeLeave = 0x2
			tme := struct {
				Size, Flags uint32
				Hwnd        uintptr
				Hover       uint32
			}{Flags: tmeLeave, Hwnd: p.hwnd}
			tme.Size = uint32(unsafe.Sizeof(tme))
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			return 0
		case wmMouseLeave:
			p.hover = -1
			procInvalidateRect.Call(p.hwnd, 0, 0)
			return 0
		case wmLButtonUp:
			x, y := lparamXY(lParam)
			p.click(p.hit(int32(x), int32(y)))
			return 0
		case wmMouseWheel:
			p.wheel(int(int16(wParam >> 16)))
			return 0
		}
	}
	r, _, _ := syscall.SyscallN(procDefWindowProcW.Addr(), hwnd, message, wParam, lParam)
	return r
}

// darkFrame asks for the window's frame in the dark (Windows 11's border,
// the caption buttons' hover in Windows 10).
func darkFrame(hwnd uintptr) {
	on := int32(1)
	procDwmSetWindowAtt.Call(hwnd, 20 /* DWMWA_USE_IMMERSIVE_DARK_MODE */, uintptr(unsafe.Pointer(&on)), 4)
}

// ncCalcSize: the window's frame without its top - the frame of a window
// without a caption still had a strip across the top (white in the light
// theme) above the title bar. Maximized, the frame lies off the screen:
// Windows' own.
func ncCalcSize(hwnd, wParam, lParam uintptr) uintptr {
	r := *(**rect)(unsafe.Pointer(&lParam)) // NCCALCSIZE_PARAMS.rgrc[0]
	top := r.Top
	ret, _, _ := syscall.SyscallN(procDefWindowProcW.Addr(), hwnd, wmNCCalcSize, wParam, lParam)
	if z, _, _ := procIsZoomed.Call(hwnd); z == 0 {
		r.Top = top
	}
	return ret
}

// ncHitTest: with the top frame gone, its few pixels at the top of the
// client area still size the window.
func ncHitTest(hwnd, lParam uintptr) (uintptr, bool) {
	x, y := lparamXY(lParam)
	var r rect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	dpi, _, _ := procGetDpiForWindow.Call(hwnd)
	edge := int32(5 * float64(max(dpi, 96)) / 96)
	if int32(y) >= r.Top+edge || int32(y) < r.Top {
		return 0, false
	}
	const htTop, htTopLeft, htTopRight = 12, 13, 14
	switch {
	case int32(x) < r.Left+2*edge:
		return htTopLeft, true
	case int32(x) >= r.Right-2*edge:
		return htTopRight, true
	}
	return htTop, true
}
