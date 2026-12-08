//go:build windows

package screen

import (
	"math"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// HDR displays. Duplicated the old way (DuplicateOutput), a display in
// HDR mode comes as 8-bit BGRA converted by Windows without the "SDR
// content brightness" - the picture looked brighter and flat. Instead it
// is duplicated as FP16 (DuplicateOutput1): scRGB, linear, 1.0 = 80 nits,
// Rec.709 primaries (sRGB's); scaled so the display's SDR white is white,
// clipped above (an HDR highlight is white), sRGB-encoded - what the
// display shows SDR content as, the desktop as one sees it.

var (
	iidIDXGIOutput5 = windows.GUID{Data1: 0x80a07424, Data2: 0xab52, Data3: 0x42eb, Data4: [8]byte{0x83, 0x3c, 0x0c, 0x42, 0xfd, 0x28, 0x2d, 0x98}}
	iidIDXGIOutput6 = windows.GUID{Data1: 0x068346e8, Data2: 0xaaec, Data3: 0x4b84, Data4: [8]byte{0xad, 0xd7, 0x13, 0x7f, 0x51, 0x3f, 0x77, 0xa1}}

	procGetDisplayConfigBufferSizes = modUser32.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig          = modUser32.NewProc("QueryDisplayConfig")
	procDisplayConfigGetDeviceInfo  = modUser32.NewProc("DisplayConfigGetDeviceInfo")
)

const (
	slotOutput5DuplicateOut1 = 26
	slotOutput6GetDesc1      = 27

	dxgiFormatR16G16B16A16F = 10
	dxgiColorSpaceHDR10     = 12 // DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020: the display is in HDR mode
)

type outputDesc1 struct {
	outputDesc
	BitsPerColor uint32
	ColorSpace   uint32
	Primaries    [8]float32
	MinLum       float32
	MaxLum       float32
	MaxFullLum   float32
}

// hdrOn: whether the output is in HDR mode now.
func hdrOn(output *comObj) bool {
	var o6 *comObj
	if hr("QueryInterface(IDXGIOutput6)", comCall(output, 0, uintptr(unsafe.Pointer(&iidIDXGIOutput6)), uintptr(unsafe.Pointer(&o6)))) != nil {
		return false
	}
	defer release(o6)
	var d outputDesc1
	if hr("GetDesc1", comCall(o6, slotOutput6GetDesc1, uintptr(unsafe.Pointer(&d)))) != nil {
		return false
	}
	return d.ColorSpace == dxgiColorSpaceHDR10
}

// duplicateFP16 duplicates the output as FP16 (needs a per-monitor DPI
// aware process: SetDPIAware).
func duplicateFP16(output, device *comObj) (*comObj, error) {
	var o5 *comObj
	if err := hr("QueryInterface(IDXGIOutput5)", comCall(output, 0, uintptr(unsafe.Pointer(&iidIDXGIOutput5)), uintptr(unsafe.Pointer(&o5)))); err != nil {
		return nil, err
	}
	defer release(o5)
	formats := []uint32{dxgiFormatR16G16B16A16F}
	var dupl *comObj
	if err := hr("DuplicateOutput1", comCall(o5, slotOutput5DuplicateOut1, uintptr(unsafe.Pointer(device)), 0, 1,
		uintptr(unsafe.Pointer(&formats[0])), uintptr(unsafe.Pointer(&dupl)))); err != nil {
		return nil, err
	}
	return dupl, nil
}

// sdrWhite is the display's SDR white in nits (Settings → Display → HDR,
// "SDR content brightness"); 80 when it can't be told.
func sdrWhite(deviceName string) float64 {
	const qdcOnlyActive, errInsufficientBuffer = 2, 122
	type luid struct{ Low, High uint32 }
	type pathInfo struct {
		SrcAdapter luid
		SrcID      uint32
		_          [2]uint32
		TgtAdapter luid
		TgtID      uint32
		_          [10]uint32 // the rest of the target, the path's flags
	}
	var paths []pathInfo
	var np uint32
	for try := 0; ; try++ { // a display added between the sizes and the query: again
		var nm uint32
		if r, _, _ := procGetDisplayConfigBufferSizes.Call(qdcOnlyActive, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&nm))); r != 0 || np == 0 {
			return 80
		}
		paths = make([]pathInfo, np)
		modes := make([][64]byte, max(nm, 1))
		r, _, _ := procQueryDisplayConfig.Call(qdcOnlyActive, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(unsafe.Pointer(&nm)), uintptr(unsafe.Pointer(&modes[0])), 0)
		if r == 0 {
			break
		}
		if r != errInsufficientBuffer || try == 2 {
			return 80
		}
	}
	type header struct {
		Type, Size uint32
		Adapter    luid
		ID         uint32
	}
	for _, p := range paths[:np] {
		src := struct {
			header
			Name [32]uint16
		}{header: header{Type: 1 /* GET_SOURCE_NAME */, Adapter: p.SrcAdapter, ID: p.SrcID}}
		src.Size = uint32(unsafe.Sizeof(src))
		if r, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&src))); r != 0 || windows.UTF16ToString(src.Name[:]) != deviceName {
			continue
		}
		white := struct {
			header
			Level uint32
		}{header: header{Type: 11 /* GET_SDR_WHITE_LEVEL */, Adapter: p.TgtAdapter, ID: p.TgtID}}
		white.Size = uint32(unsafe.Sizeof(white))
		if r, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&white))); r != 0 || white.Level == 0 {
			return 80
		}
		return float64(white.Level) / 1000 * 80 // in 1/1000 of 80 nits
	}
	return 80
}

// hdrLUT maps an FP16 channel (its bits) to the 8-bit sRGB value: scaled
// by 80 / the SDR white, clipped, encoded.
func hdrLUT(white float64) *[65536]byte {
	lut := new([65536]byte)
	k := 80 / white
	for b := range lut {
		v := half(uint16(b)) * k
		switch {
		case v != v || v <= 0: // NaN, negative (out of the sRGB gamut)
			v = 0
		case v >= 1:
			v = 1
		case v <= 0.0031308:
			v *= 12.92
		default:
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		lut[b] = byte(v*255 + 0.5)
	}
	return lut
}

// half is an IEEE 754 binary16 value.
func half(h uint16) float64 {
	sign := 1.0
	if h&0x8000 != 0 {
		sign = -1
	}
	exp, frac := int(h>>10&0x1F), float64(h&0x3FF)
	switch exp {
	case 0:
		return sign * frac / 1024 * math.Pow(2, -14)
	case 31:
		if frac != 0 {
			return math.NaN()
		}
		return sign * math.Inf(1)
	}
	return sign * (1 + frac/1024) * math.Pow(2, float64(exp-15))
}

// fp16ToBGRA converts a mapped FP16 picture (pitch bytes a row) into dst
// (BGRA, w*4 a row), in bands on every core: a 4K picture is 8 million
// pixels.
func fp16ToBGRA(dst []byte, src unsafe.Pointer, pitch, w, h int, lut *[65536]byte) {
	n := min(runtime.NumCPU(), 8, h)
	var wg sync.WaitGroup
	for k := range n {
		y0, y1 := h*k/n, h*(k+1)/n
		wg.Add(1)
		go func() {
			defer wg.Done()
			for y := y0; y < y1; y++ {
				in := unsafe.Slice((*uint16)(unsafe.Add(src, y*pitch)), w*4)
				out := dst[y*w*4 : (y+1)*w*4]
				for x := 0; x < w; x++ {
					out[x*4] = lut[in[x*4+2]]   // B
					out[x*4+1] = lut[in[x*4+1]] // G
					out[x*4+2] = lut[in[x*4]]   // R
					out[x*4+3] = 255
				}
			}
		}()
	}
	wg.Wait()
}
