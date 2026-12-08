//go:build windows

package screen

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"unsafe"
)

// The Actions panel of a Windows worker that can everything: what it
// shows, drawn in a bitmap - LONGARM_PANEL_PNG=<file> saves it (to look
// at a change of its looks without a worker).
func TestPanelDraw(t *testing.T) {
	w := &Window{Name: "w1", OnKey: func(uint16, bool) {}, OnSAS: func() {}}
	w.Chrome = &Chrome{
		Security: func() string { return "direct · end-to-end TLS · owner only" },
		Can: map[string]bool{"quality": true, "privacy": true, "lock_on_leave": true, "lock": true, "sound": true,
			"microphone": true, "virtual_display": true, "sessions": true},
		On:       map[string]bool{"sound": true},
		Displays: []Display{{W: 3840, H: 2160}, {W: 2560, H: 1440}},
		Sessions: []Session{{ID: 1, User: `PC\alice`, Console: true, State: "active"}, {ID: 2, User: `PC\bob`, State: "disconnected"}},
		Quality:  "auto", QualityLevel: "balanced",
		SetOption: func(string, bool) {}, SwitchDisplay: func(int) {}, SwitchSession: func(uint32) {},
		SetVirtualDisplay: func(bool, int, int) {}, SetQuality: func(string) {}, Lock: func() {},
	}
	p := &panel{owner: w, hover: -1}
	p.layout()
	want := map[string]bool{"Disconnect": false, "Next screen": false, "Auto": false, "Display 2": false, "Virtual display": false,
		`PC\bob  (disconnected)`: false, "Privacy mode": false, "Microphone": false, "Lock": false, "Task Manager": false}
	for _, it := range p.items {
		if _, ok := want[it.label]; ok {
			want[it.label] = true
		}
	}
	for l, seen := range want {
		if !seen {
			t.Errorf("no %q in the panel", l)
		}
	}

	width, height := p.px(panelW), p.content
	bi := bitmapInfoHeader{Width: width, Height: -height, Planes: 1, BitCount: 32}
	bi.Size = uint32(unsafe.Sizeof(bi))
	dc, _, _ := procCreateCompatDC.Call(0)
	defer procDeleteDC.Call(dc)
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 {
		t.Fatal("CreateDIBSection")
	}
	defer procDeleteObject.Call(bmp)
	procSelectObject.Call(dc, bmp)
	p.draw(dc, rect{0, 0, width, height})
	px := unsafe.Slice((*byte)(bits), int(width*height*4))
	img := image.NewRGBA(image.Rect(0, 0, int(width), int(height)))
	lit := 0
	for i := 0; i < int(width*height); i++ {
		b, g, r := px[i*4], px[i*4+1], px[i*4+2]
		img.Set(i%int(width), i/int(width), color.RGBA{r, g, b, 255})
		if r > 200 && g > 200 && b > 200 {
			lit++
		}
	}
	if lit == 0 {
		t.Error("nothing drawn (no text)")
	}
	if out := os.Getenv("LONGARM_PANEL_PNG"); out != "" {
		f, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}
