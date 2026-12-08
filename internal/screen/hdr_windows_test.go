//go:build windows

package screen

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

// binary16 values, and the table: SDR white is white, black black, above
// white clipped, a darker white level brightens.
func TestHDRConversion(t *testing.T) {
	for bits, want := range map[uint16]float64{0x3C00: 1, 0xC000: -2, 0x3800: 0.5, 0x0000: 0, 0x7BFF: 65504} {
		if got := half(bits); got != want {
			t.Errorf("half(%#04x) = %v, want %v", bits, got, want)
		}
	}
	lut := hdrLUT(80) // SDR white 80 nits: scRGB 1.0 is white
	if lut[0x3C00] != 255 || lut[0] != 0 || lut[0x4400] != 255 || lut[0xBC00] != 0 {
		t.Errorf("80 nits: 1.0→%d 0→%d 4.0→%d -1→%d", lut[0x3C00], lut[0], lut[0x4400], lut[0xBC00])
	}
	if lut[0x3800] != 188 { // 0.5 linear is 188 in sRGB
		t.Errorf("0.5 → %d, want 188", lut[0x3800])
	}
	lut = hdrLUT(240) // white at 240 nits: scRGB 3.0 is white, 1.0 a third
	if lut[0x4200] != 255 || lut[0x3C00] != 156 {
		t.Errorf("240 nits: 3.0→%d 1.0→%d (want 255, 156)", lut[0x4200], lut[0x3C00])
	}
	// a picture: R G B A halves to B G R A bytes
	src := []uint16{0x3C00, 0x3800, 0x0000, 0x3C00, 0, 0, 0x3C00, 0x3C00}
	dst := make([]byte, 8)
	fp16ToBGRA(dst, unsafe.Pointer(&src[0]), 16, 2, 1, hdrLUT(80))
	if want := []byte{0, 188, 255, 255, 255, 0, 0, 255}; string(dst) != string(want) {
		t.Errorf("fp16ToBGRA = %v, want %v", dst, want)
	}
}

// This machine's displays: which are HDR, their SDR white, and that one
// duplicates (FP16 where HDR) with a picture. Informational: a CI runner
// has no HDR display; LONGARM_TEST_CAPTURE=1 runs it.
func TestHDRCapture(t *testing.T) {
	if os.Getenv("LONGARM_TEST_CAPTURE") == "" {
		t.Skip("LONGARM_TEST_CAPTURE=1 captures this machine's displays")
	}
	if os.Getenv("LONGARM_TEST_PROCESS_UNAWARE") == "" { // the thread's awareness alone (longarmd in-process)
		SetDPIAware()
	}
	ds, err := Displays()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		c, err := Open(d.Index)
		if err != nil {
			t.Errorf("display %d: %v", d.Index, err)
			continue
		}
		var lit, n int
		got := false
		for i := 0; i < 20 && !got; i++ {
			dirty, err := c.Next(200)
			if err != nil {
				t.Fatalf("display %d: %v", d.Index, err)
			}
			got = dirty != nil
		}
		if !got {
			t.Errorf("display %d: no picture in 4 s", d.Index)
		}
		f := c.Frame()
		for i := 0; i+3 < len(f); i += 4 * 997 {
			lit += int(f[i]) + int(f[i+1]) + int(f[i+2])
			n += 3
		}
		t.Logf("display %d %s %dx%d: HDR %v, SDR white %.0f nits, mean %d", d.Index, d.Name, c.W, c.H, c.hdr != nil, sdrWhite(d.Name), lit/max(n, 1))
		if dir := os.Getenv("LONGARM_TEST_CAPTURE_PNG"); dir != "" { // a quarter of it, to look at
			savePNG(t, filepath.Join(dir, fmt.Sprintf("display%d.png", d.Index)), f, c.W, c.H)
		}
		c.Close()
	}
}

func savePNG(t *testing.T, path string, bgra []byte, w, h int) {
	img := image.NewRGBA(image.Rect(0, 0, w/4, h/4))
	for y := 0; y < h/4; y++ {
		for x := 0; x < w/4; x++ {
			i := (y*4*w + x*4) * 4
			img.Set(x, y, color.RGBA{bgra[i+2], bgra[i+1], bgra[i], 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)
}

// A 4K picture's conversion (every frame of an HDR display).
func BenchmarkFP16ToBGRA4K(b *testing.B) {
	w, h := 3840, 2160
	src := make([]uint16, w*h*4)
	dst := make([]byte, w*h*4)
	lut := hdrLUT(272)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fp16ToBGRA(dst, unsafe.Pointer(&src[0]), w*8, w, h, lut)
	}
}
