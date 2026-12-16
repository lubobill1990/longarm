//go:build windows

package screen

import (
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The viewer's own title bar (Chrome). In a window it is the window's title
// bar - across the top, the video below it; drag it to move the window,
// double-click for full screen. In full screen it is Remote Desktop's
// connection bar: a strip at the top with a pin; unpinned it hides a moment
// after the pointer leaves and comes back at the top edge. There, drag its
// edges to make it wider or narrower and drag it to move it along the top;
// both are kept for the next session (HKCU\Software\Longarm\Viewer).
//
// Few words: icons say what is what, each with a tooltip - left the
// connection's security (a shield: end-to-end TLS, the owner only), how it
// goes (a link: direct; a cloud: through a relay) and the worker's name;
// right Actions (panel_windows.go: the picture, the screens, security,
// sound, shortcuts - the phone's Actions), then minimize, full screen /
// window, close. It never takes the keyboard (WS_EX_NOACTIVATE): keys keep
// going to the worker.

var (
	procCreateFontW      = modGDI32.NewProc("CreateFontW")
	procSelectObject     = modGDI32.NewProc("SelectObject")
	procSetBkMode        = modGDI32.NewProc("SetBkMode")
	procSetTextColor     = modGDI32.NewProc("SetTextColor")
	procCreateSolidBrush = modGDI32.NewProc("CreateSolidBrush")
	procDrawTextW        = modUser32.NewProc("DrawTextW")
	procFillRect         = modUser32.NewProc("FillRect")
	procFrameRect        = modUser32.NewProc("FrameRect")
	procBeginPaint       = modUser32.NewProc("BeginPaint")
	procEndPaint         = modUser32.NewProc("EndPaint")
	procInvalidateRect   = modUser32.NewProc("InvalidateRect")
	procGetCursorPos     = modUser32.NewProc("GetCursorPos")
	procGetDpiForWindow  = modUser32.NewProc("GetDpiForWindow")
	procSetTimer         = modUser32.NewProc("SetTimer")
	procKillTimer        = modUser32.NewProc("KillTimer")
	procSendMessageW     = modUser32.NewProc("SendMessageW")
	procClientToScreen   = modUser32.NewProc("ClientToScreen")
	procScreenToClient   = modUser32.NewProc("ScreenToClient")
	procMessageBoxW      = modUser32.NewProc("MessageBoxW")
)

const (
	wmPaint          = 0x000F
	wmTimer          = 0x0113
	wmLButtonDblClk  = 0x0203
	wmNCLButtonDown  = 0x00A1
	htCaption        = 2
	wsExToolWin      = 0x00000080
	wsExNoActive     = 0x08000000
	swHide           = 0
	swShowNA         = 8 // shown, not activated
	swMinimize       = 6
	csDblClks        = 0x0008
	idcSizeWE        = 32644
	wmCaptureChanged = 0x0215
	wmDPIChanged     = 0x02E0

	barFullW     = 520 // full screen strip, at 96 DPI (until dragged to another width)
	barMinW      = 260 // the narrowest strip: the buttons, the icons, a little of the name
	barH         = 32  // at 96 DPI
	barBtnW      = 44
	barInfoW     = 28 // an icon at the left
	barEdge      = 6  // the grip at each end of the full screen strip
	barHideAfter = 1500 * time.Millisecond
	barTipAfter  = 400 * time.Millisecond

	timerHide = 1
	timerTip  = 2

	accent = 0xD47800 // BGR of #0078D4
	green  = 0x7AC77A // BGR: the shield, a direct path
	amber  = 0x3CA3E8 // BGR of #E8A33C: a relayed path
)

// Segoe MDL2 Assets glyphs.
const (
	glyphShield     = string(rune(0xEA18))
	glyphLink       = string(rune(0xE71B))
	glyphCloud      = string(rune(0xE753))
	glyphPin        = string(rune(0xE718))
	glyphPinned     = string(rune(0xE840))
	glyphMinimize   = string(rune(0xE921))
	glyphFullscreen = string(rune(0xE740))
	glyphWindow     = string(rune(0xE73F))
	glyphClose      = string(rune(0xE8BB))
)

type paintStruct struct {
	HDC       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type point struct{ X, Y int32 }

// barButton is one button - or, at the left, an icon that says something
// (info): what it is, its glyph and colour, whether it is on, its tooltip.
type barButton struct {
	id    string
	glyph string
	color uint32 // info icons
	on    bool
	tip   string
	r     rect
}

// barDrag: what a press in the full screen strip does as the pointer moves.
const (
	dragNone = iota
	dragMove
	dragLeft
	dragRight
)

type bar struct {
	owner       *Window
	hwnd        uintptr
	pinned      bool
	shown       bool
	lastInside  time.Time
	hover       string // the button or icon under the pointer
	buttons     []barButton
	info        []barButton // the icons at the left, then the name (id "name")
	font, icons uintptr
	fontDPI     uint32

	// full screen: the strip's width (DIPs) and where along the top
	// (0: left, 1: right); kept in the registry
	fullW int32
	pos   float64
	// fullW0, pos0: the kept geometry when the drag began (saved only if
	// the drag changed it)
	fullW0 int32
	pos0   float64
	// a press in the strip: what it moves, where it began (screen x), the
	// strip's left and width then; moved: it did (no click then)
	drag                     int
	dragX, dragLeft0, dragW0 int32
	moved                    bool

	tip *barTip
}

var theBar *bar

func (b *bar) scale() float64 {
	dpi, _, _ := procGetDpiForWindow.Call(b.hwnd)
	if dpi == 0 {
		dpi = 96
	}
	return float64(dpi) / 96
}

// height is the title bar's height in pixels (the video goes below it in a
// window).
func (b *bar) height() int32 { return int32(barH * b.scale()) }

func newBar(owner *Window) *bar {
	if theBar != nil {
		return theBar
	}
	b := &bar{owner: owner, pinned: true, fullW: barFullW, pos: 0.5}
	b.load()
	cls, _ := windows.UTF16PtrFromString("LongarmDesktopBar")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	wc := wndClassEx{Style: csDblClks, WndProc: windows.NewCallback(barProc), Cursor: cursor, ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	// Owned by the viewer: always above it, minimized and gone with it.
	b.hwnd, _, _ = procCreateWindowExW.Call(wsExToolWin|wsExNoActive, uintptr(unsafe.Pointer(cls)), 0, wsPopup,
		0, 0, barFullW, barH, uintptr(owner.HWND), 0, 0, 0)
	b.tip = newBarTip(b)
	theBar = b
	return b
}

// The full screen strip's width and place, for the next session.
const barKey = `Software\Longarm\Viewer`

func (b *bar) load() {
	k, err := registry.OpenKey(registry.CURRENT_USER, barKey, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if w, _, err := k.GetIntegerValue("BarWidth"); err == nil && w >= barMinW && w < 10000 {
		b.fullW = int32(w)
	}
	if p, _, err := k.GetIntegerValue("BarPos"); err == nil && p <= 1000 {
		b.pos = float64(p) / 1000
	}
}

func (b *bar) save() {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, barKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	k.SetDWordValue("BarWidth", uint32(b.fullW))
	k.SetDWordValue("BarPos", uint32(b.pos*1000+0.5))
}

// area is where the bar goes, in screen pixels: the viewer's client area.
func (b *bar) area() (left, top, width int32) {
	var r rect
	procGetClientRect.Call(uintptr(b.owner.HWND), uintptr(unsafe.Pointer(&r)))
	var tl point
	procClientToScreen.Call(uintptr(b.owner.HWND), uintptr(unsafe.Pointer(&tl)))
	return tl.X, tl.Y, r.Right - r.Left
}

// minWidth is the narrowest strip in pixels: its buttons and icons, and a
// little of the name (at least barMinW).
func (b *bar) minWidth() int32 {
	s := b.scale()
	btns := 4 // close, window, minimize, pin (full screen)
	if b.owner.Chrome != nil {
		btns++ // Actions
	}
	icons := 1
	if c := b.owner.Chrome; c != nil && c.Path != nil {
		icons++
	}
	return max(int32(float64(btns*barBtnW+icons*barInfoW+8+60)*s+0.5), int32(barMinW*s+0.5))
}

// stripWidth is the full screen strip's width in pixels within w: as kept,
// at least minWidth.
func (b *bar) stripWidth(w int32) int32 {
	return min(max(int32(float64(b.fullW)*b.scale()+0.5), b.minWidth()), w)
}

// cancelTip: no tooltip now, nor one about to come.
func (b *bar) cancelTip() {
	procKillTimer.Call(b.hwnd, timerTip)
	b.tip.hide()
}

// place puts the bar where it belongs: across the top of the window's
// client area, or the strip at the top of the screen in full screen.
func (b *bar) place() {
	if b.hwnd == 0 {
		return
	}
	x, y, w := b.area()
	h := b.height()
	if b.owner.fullscreen {
		fw := b.stripWidth(w)
		x, w = x+int32(b.pos*float64(w-fw)+0.5), fw
	}
	const swpNoActivate, swpShowWindow = 0x0010, 0x0040
	procSetWindowPos.Call(b.hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate|swpShowWindow)
	b.shown = true
	b.layout()
	procInvalidateRect.Call(b.hwnd, 0, 0)
}

// show: full screen's "come back" (and the window's bar after a move).
func (b *bar) show() {
	b.lastInside = time.Now()
	b.place()
	procSetTimer.Call(b.hwnd, timerHide, 200, 0)
}

func (b *bar) hide() {
	if b.hwnd == 0 || !b.shown {
		return
	}
	b.shown = false
	b.cancelTip()
	procKillTimer.Call(b.hwnd, timerHide)
	procShowWindow.Call(b.hwnd, swHide)
}

// tick: in full screen, unpinned, the bar goes once the pointer has been
// away a moment.
func (b *bar) tick() {
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	var r rect
	procGetWindowRect.Call(b.hwnd, uintptr(unsafe.Pointer(&r)))
	inside := p.X >= r.Left && p.X < r.Right && p.Y >= r.Top && p.Y < r.Bottom+4
	if inside || b.drag != dragNone {
		b.lastInside = time.Now()
	} else if b.hover != "" {
		b.setHover("")
	}
	if b.owner.fullscreen && !b.pinned && !inside && b.drag == dragNone && time.Since(b.lastInside) > barHideAfter {
		b.hide()
	}
}

// setHover: the pointer is over id now ("": none) - redrawn, its tooltip
// a moment later.
func (b *bar) setHover(id string) {
	if id == b.hover {
		return
	}
	b.hover = id
	b.cancelTip()
	if id != "" && b.drag == dragNone {
		procSetTimer.Call(b.hwnd, timerTip, uintptr(barTipAfter/time.Millisecond), 0)
	}
	procInvalidateRect.Call(b.hwnd, 0, 0)
}

// pathIcon: the path's glyph, colour and tooltip ("": no icon).
func pathIcon(kind string) (glyph string, color uint32, tip string) {
	switch kind {
	case "":
		return "", 0, ""
	case "direct":
		return glyphLink, green, "Direct: straight to the worker"
	}
	return glyphCloud, amber, "Through a relay (" + kind + "): end-to-end encrypted, slower than a direct path"
}

// workerName: the window title without "Longarm - ".
func (b *bar) workerName() string {
	return strings.TrimPrefix(b.owner.Name, "Longarm - ")
}

// layout decides the buttons and their places (right to left) and the
// icons at the left.
func (b *bar) layout() {
	c := b.owner.Chrome
	var r rect
	procGetClientRect.Call(b.hwnd, uintptr(unsafe.Pointer(&r)))
	s := b.scale()
	h, bw := r.Bottom, int32(barBtnW*s)
	var btns []barButton
	add := func(id, glyph string, on bool, tip string) {
		btns = append(btns, barButton{id: id, glyph: glyph, on: on, tip: tip})
	}
	add("close", glyphClose, false, "Disconnect and close")
	if b.owner.fullscreen {
		add("window", glyphWindow, false, "Leave full screen (Ctrl+Alt+Enter)")
	} else {
		add("fullscreen", glyphFullscreen, false, "Full screen (Ctrl+Alt+Enter)")
	}
	add("minimize", glyphMinimize, false, "Minimize")
	if b.owner.fullscreen {
		pin, tip := glyphPin, "Pin the bar (it stays)"
		if b.pinned {
			pin, tip = glyphPinned, "Unpin the bar (it hides; the top edge brings it back)"
		}
		add("pin", pin, b.pinned, tip)
	}
	if c != nil {
		add("actions", glyphMore, panelOpen(), "Actions: the picture, screens, security, sound, shortcuts")
	}
	x := r.Right
	for i := range btns {
		btns[i].r = rect{x - bw, 0, x, h}
		x -= bw
	}
	b.buttons = btns

	// The left: security, the path, the name.
	var info []barButton
	ix := int32(4 * s)
	icon := func(id, glyph string, color uint32, tip string) {
		w := int32(barInfoW * s)
		info = append(info, barButton{id: id, glyph: glyph, color: color, tip: tip, r: rect{ix, 0, ix + w, h}})
		ix += w
	}
	icon("security", glyphShield, green, "End-to-end TLS: only you, the worker's owner, see and use it")
	if c != nil && c.Path != nil {
		if g, col, tip := pathIcon(c.Path()); g != "" {
			icon("path", g, col, tip)
		}
	}
	nameTip := b.workerName()
	if c != nil && c.Security != nil {
		nameTip += "  ·  " + c.Security()
	}
	nl, nr := ix+int32(4*s), x-int32(6*s)
	info = append(info, barButton{id: "name", tip: nameTip, r: rect{nl, 0, max(nr, nl), h}})
	b.info = info
}

func (b *bar) fonts() {
	dpi, _, _ := procGetDpiForWindow.Call(b.hwnd)
	if b.font != 0 && uint32(dpi) == b.fontDPI {
		return
	}
	if b.font != 0 {
		procDeleteObject.Call(b.font)
		procDeleteObject.Call(b.icons)
	}
	b.fontDPI = uint32(dpi)
	s := b.scale()
	face := func(name string, px float64) uintptr {
		n, _ := windows.UTF16PtrFromString(name)
		f, _, _ := procCreateFontW.Call(uintptr(int32(-px*s)), 0, 0, 0, 400, 0, 0, 0, 1 /* DEFAULT_CHARSET */, 0, 0, 5 /* CLEARTYPE_QUALITY */, 0, uintptr(unsafe.Pointer(n)))
		return f
	}
	b.font, b.icons = face("Segoe UI", 12), face("Segoe MDL2 Assets", 11)
}

const dtCenter, dtVCenter, dtSingle, dtCalcRect, dtEllipsis = 0x1, 0x4, 0x20, 0x400, 0x8000

func (b *bar) paint() {
	var ps paintStruct
	dc, _, _ := procBeginPaint.Call(b.hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(b.hwnd, uintptr(unsafe.Pointer(&ps)))
	b.fonts()
	if b.buttons == nil {
		b.layout()
	}
	var r rect
	procGetClientRect.Call(b.hwnd, uintptr(unsafe.Pointer(&r)))
	fill := func(r rect, rgb uint32) {
		br, _, _ := procCreateSolidBrush.Call(uintptr(rgb))
		procFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), br)
		procDeleteObject.Call(br)
	}
	fill(r, 0x202020)
	procSetBkMode.Call(dc, 1) // TRANSPARENT
	text := func(s string, r rect, font uintptr, color uint32, flags uintptr) {
		u, _ := windows.UTF16FromString(s)
		procSelectObject.Call(dc, font)
		procSetTextColor.Call(dc, uintptr(color))
		procDrawTextW.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), flags)
	}
	for _, btn := range b.buttons {
		switch {
		case btn.id == b.hover && btn.id == "close":
			fill(btn.r, 0x2311E8) // red (BGR)
		case btn.on && btn.id == "actions": // open: a quiet mark, the panel says the rest
			fill(btn.r, 0x3C3C3C)
		case btn.on:
			fill(btn.r, accent)
		case btn.id == b.hover:
			fill(btn.r, 0x3C3C3C)
		}
		text(btn.glyph, btn.r, b.icons, 0xF0F0F0, dtCenter|dtVCenter|dtSingle)
	}
	for _, it := range b.info {
		if it.id == "name" {
			text(b.workerName(), it.r, b.font, 0xD8D8D8, dtVCenter|dtSingle|dtEllipsis)
			continue
		}
		if it.id == b.hover {
			fill(it.r, 0x2C2C2C)
		}
		text(it.glyph, it.r, b.icons, it.color, dtCenter|dtVCenter|dtSingle)
	}
	if b.owner.fullscreen && (b.hover == "edge" || b.drag != dragNone) {
		// the grips: the strip can be dragged wider or narrower
		e := int32(2 * b.scale())
		fill(rect{0, r.Top + e*3, e, r.Bottom - e*3}, 0x5A5A5A)
		fill(rect{r.Right - e, r.Top + e*3, r.Right, r.Bottom - e*3}, 0x5A5A5A)
	}
}

// hit is the button or icon at x, y ("edge": a grip of the full screen
// strip, "": none).
func (b *bar) hit(x, y int32) string {
	if b.owner.fullscreen {
		var r rect
		procGetClientRect.Call(b.hwnd, uintptr(unsafe.Pointer(&r)))
		if e := int32(barEdge * b.scale()); x < e || x >= r.Right-e {
			return "edge"
		}
	}
	for _, list := range [][]barButton{b.buttons, b.info} {
		for _, btn := range list {
			if x >= btn.r.Left && x < btn.r.Right && y >= btn.r.Top && y < btn.r.Bottom {
				return btn.id
			}
		}
	}
	return ""
}

// clickable: a button (the icons and the name only say something).
func (b *bar) clickable(id string) bool {
	for _, btn := range b.buttons {
		if btn.id == id {
			return true
		}
	}
	return false
}

// tipFor is the tooltip of id ("": none).
func (b *bar) tipFor(id string) string {
	for _, list := range [][]barButton{b.buttons, b.info} {
		for _, btn := range list {
			if btn.id == id {
				return btn.tip
			}
		}
	}
	if id == "edge" {
		return "Drag to make the bar wider or narrower"
	}
	return ""
}

func (b *bar) click(id string) {
	b.cancelTip()
	switch id {
	case "close":
		b.owner.Close()
		return
	case "minimize":
		procShowWindow.Call(uintptr(b.owner.HWND), swMinimize)
	case "fullscreen", "window":
		b.owner.ToggleFullscreen()
	case "pin":
		b.pinned = !b.pinned
		b.lastInside = time.Now()
	case "actions":
		newPanel(b.owner).toggle()
	}
	b.layout()
	procInvalidateRect.Call(b.hwnd, 0, 0)
}

// startDrag: a press at client x of the full screen strip - a grip
// resizes it, elsewhere (not a button) it moves along the top.
func (b *bar) startDrag(x int32) {
	var r rect
	procGetWindowRect.Call(b.hwnd, uintptr(unsafe.Pointer(&r)))
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	switch e := int32(barEdge * b.scale()); {
	case x < e:
		b.drag = dragLeft
	case x >= r.Right-r.Left-e:
		b.drag = dragRight
	default:
		b.drag = dragMove
	}
	b.dragX, b.dragLeft0, b.dragW0, b.moved = p.X, r.Left, r.Right-r.Left, false
	b.fullW0, b.pos0 = b.fullW, b.pos
	b.cancelTip()
	procSetCapture.Call(b.hwnd)
}

// dragTo follows the pointer during a drag: the strip's new place and
// width within the viewer, kept as fullW and pos.
func (b *bar) dragTo() {
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	dx := p.X - b.dragX
	if !b.moved && dx > -3 && dx < 3 {
		return
	}
	b.moved = true
	ax, ay, aw := b.area()
	minW := b.minWidth()
	left, w := b.dragLeft0, b.dragW0
	switch b.drag {
	case dragMove:
		left = min(max(b.dragLeft0+dx, ax), ax+aw-w)
	case dragLeft:
		left = min(max(b.dragLeft0+dx, ax), b.dragLeft0+b.dragW0-minW)
		w = b.dragLeft0 + b.dragW0 - left
	case dragRight:
		w = min(max(b.dragW0+dx, minW), ax+aw-b.dragLeft0)
	}
	if b.drag != dragMove { // a move keeps the width as kept
		b.fullW = int32(float64(w)/b.scale() + 0.5)
	}
	if aw > w { // one as wide as the viewer has nowhere to go: its place stays
		b.pos = float64(left-ax) / float64(aw-w)
	}
	const swpNoActivate = 0x0010
	procSetWindowPos.Call(b.hwnd, 0, uintptr(left), uintptr(ay), uintptr(w), uintptr(b.height()), swpNoActivate)
	b.layout()
	procInvalidateRect.Call(b.hwnd, 0, 0)
}

func (b *bar) endDrag() {
	if b.drag == dragNone {
		return
	}
	b.drag = dragNone
	procReleaseCapture.Call()
	b.dragDone()
}

// dragDone: the drag is over (released, or the capture went elsewhere) -
// kept if it changed the strip.
func (b *bar) dragDone() {
	b.drag = dragNone
	if b.moved && (b.fullW != b.fullW0 || b.pos != b.pos0) {
		b.save()
	}
	b.moved = false
	procInvalidateRect.Call(b.hwnd, 0, 0)
}

// sessionLabel: "CPC\alice - disconnected", "the sign-in screen", ...
func sessionLabel(s Session) string {
	who := s.User
	if who == "" {
		who = "the sign-in screen"
	}
	switch {
	case s.Console:
		return who + "  (shown)"
	case s.State == "disconnected":
		return who + "  (disconnected)"
	case s.Station != "":
		return who + "  (over Remote Desktop: " + s.Station + ")"
	}
	return who + "  (" + s.State + ")"
}

// Refresh redraws the title bar after the viewer changed Chrome.
func (w *Window) Refresh() {
	if theBar != nil && theBar.shown {
		theBar.layout()
		procInvalidateRect.Call(theBar.hwnd, 0, 0)
	}
	if panelOpen() {
		thePanel.layout()
		procInvalidateRect.Call(thePanel.hwnd, 0, 0)
	}
}

// TopInset is how much of the client area the title bar covers (the video
// goes below it; nothing in full screen).
func (w *Window) TopInset() int {
	if w.fullscreen || theBar == nil {
		return 0
	}
	return int(theBar.height())
}

func barProc(hwnd, message, wParam, lParam uintptr) uintptr {
	b := theBar
	if b != nil && hwnd == b.hwnd {
		switch message {
		case wmNCHitTest:
			// its top few pixels: the window's frame (ncHitTest), under it
			if !b.owner.fullscreen {
				if _, ok := ncHitTest(uintptr(b.owner.HWND), lParam); ok {
					return htTransp
				}
			}
		case wmSetCursor:
			var p point
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
			procScreenToClient.Call(b.hwnd, uintptr(unsafe.Pointer(&p)))
			if b.drag == dragLeft || b.drag == dragRight || (b.drag == dragNone && b.hit(p.X, p.Y) == "edge") {
				c, _, _ := procLoadCursorW.Call(0, idcSizeWE)
				procSetCursor.Call(c)
				return 1
			}
		case wmCaptureChanged:
			// the capture went elsewhere: the drag is over (not ours to release)
			if b.drag != dragNone {
				b.dragDone()
			}
			return 0
		case wmDisplayChange, wmDPIChanged:
			// another display size or scale: the strip in its place again
			if b.shown {
				b.cancelTip()
				b.place()
			}
			return 0
		case wmPaint:
			b.paint()
			return 0
		case wmEraseBkgnd:
			return 1
		case wmTimer:
			switch wParam {
			case timerTip:
				procKillTimer.Call(b.hwnd, timerTip)
				// still over it, the bar still there (a click, a hide or a
				// change of full screen came between)
				var p point
				procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
				procScreenToClient.Call(b.hwnd, uintptr(unsafe.Pointer(&p)))
				if t := b.tipFor(b.hover); t != "" && b.drag == dragNone && b.shown && b.hit(p.X, p.Y) == b.hover {
					b.tip.show(t)
				}
			default:
				b.tick()
			}
			return 0
		case wmMouseMove:
			if b.drag != dragNone {
				b.dragTo()
				return 0
			}
			x, y := lparamXY(lParam)
			b.setHover(b.hit(int32(x), int32(y)))
			b.lastInside = time.Now()
			procSetTimer.Call(b.hwnd, timerHide, 200, 0) // notices the pointer leaving
			return 0
		case wmLButtonDown:
			x, y := lparamXY(lParam)
			h := b.hit(int32(x), int32(y))
			switch {
			case b.owner.fullscreen && !b.clickable(h):
				// the strip: its grips resize it, the rest moves it along the top
				b.startDrag(int32(x))
			case !b.clickable(h) && !b.owner.fullscreen:
				// The bar is the window's title bar: drag the window.
				procReleaseCapture.Call()
				procSendMessageW.Call(uintptr(b.owner.HWND), wmNCLButtonDown, htCaption, 0)
			}
			return 0
		case wmLButtonUp:
			if b.drag != dragNone {
				b.endDrag()
				return 0
			}
			x, y := lparamXY(lParam)
			if h := b.hit(int32(x), int32(y)); b.clickable(h) {
				b.click(h)
			}
			return 0
		case wmLButtonDblClk:
			x, y := lparamXY(lParam)
			if h := b.hit(int32(x), int32(y)); !b.clickable(h) && h != "edge" {
				b.endDrag()
				b.owner.ToggleFullscreen()
			}
			return 0
		}
	}
	r, _, _ := syscall.SyscallN(procDefWindowProcW.Addr(), hwnd, message, wParam, lParam)
	return r
}

// barTip is the bar's tooltip: a small dark box under the pointer with
// what an icon or button is. Never activated, the pointer goes through it.
type barTip struct {
	bar  *bar
	hwnd uintptr
	text string
}

var theTip *barTip

func newBarTip(b *bar) *barTip {
	t := &barTip{bar: b}
	cls, _ := windows.UTF16PtrFromString("LongarmDesktopTip")
	wc := wndClassEx{WndProc: windows.NewCallback(tipProc), ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	t.hwnd, _, _ = procCreateWindowExW.Call(wsExToolWin|wsExNoActive|wsExTopmost|wsExTransparent, uintptr(unsafe.Pointer(cls)), 0, wsPopup,
		0, 0, 10, 10, b.hwnd, 0, 0, 0)
	theTip = t
	return t
}

// show puts text under the pointer, below the bar, inside the viewer.
func (t *barTip) show(text string) {
	if t == nil || t.hwnd == 0 {
		return
	}
	t.text = text
	b := t.bar
	b.fonts()
	s := b.scale()
	pad := int32(8 * s)
	// its size: the text's, one line
	dc, _, _ := procGetDC.Call(t.hwnd)
	procSelectObject.Call(dc, b.font)
	u, _ := windows.UTF16FromString(text)
	tr := rect{0, 0, 4000, 100}
	procDrawTextW.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&tr)), dtCalcRect|dtSingle)
	procReleaseDC.Call(t.hwnd, dc)
	ax, _, aw := b.area()
	// no wider than the viewer (painted with an ellipsis then)
	w, h := min(tr.Right+2*pad, aw), tr.Bottom+pad
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	var br rect
	procGetWindowRect.Call(b.hwnd, uintptr(unsafe.Pointer(&br)))
	x := min(max(p.X-w/2, ax), ax+aw-w)
	const swpNoActivate, swpShowWindow = 0x0010, 0x0040
	const hwndTopmost = ^uintptr(0) // (HWND)-1
	procSetWindowPos.Call(t.hwnd, hwndTopmost, uintptr(x), uintptr(br.Bottom+int32(4*s)), uintptr(w), uintptr(h), swpNoActivate|swpShowWindow)
	procInvalidateRect.Call(t.hwnd, 0, 0)
}

func (t *barTip) hide() {
	if t == nil || t.hwnd == 0 || t.text == "" {
		return
	}
	t.text = ""
	procShowWindow.Call(t.hwnd, swHide)
}

func tipProc(hwnd, message, wParam, lParam uintptr) uintptr {
	t := theTip
	if t != nil && hwnd == t.hwnd {
		switch message {
		case wmNCHitTest:
			return htTransp
		case wmEraseBkgnd:
			return 1
		case wmPaint:
			var ps paintStruct
			dc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			var r rect
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
			bg, _, _ := procCreateSolidBrush.Call(0x2B2B2B)
			procFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), bg)
			procDeleteObject.Call(bg)
			edge, _, _ := procCreateSolidBrush.Call(0x4A4A4A)
			procFrameRect.Call(dc, uintptr(unsafe.Pointer(&r)), edge)
			procDeleteObject.Call(edge)
			if t.text != "" {
				procSetBkMode.Call(dc, 1)
				procSelectObject.Call(dc, t.bar.font)
				procSetTextColor.Call(dc, 0xE8E8E8)
				u, _ := windows.UTF16FromString(t.text)
				procDrawTextW.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), dtCenter|dtVCenter|dtSingle|dtEllipsis)
			}
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			return 0
		}
	}
	r, _, _ := syscall.SyscallN(procDefWindowProcW.Addr(), hwnd, message, wParam, lParam)
	return r
}
