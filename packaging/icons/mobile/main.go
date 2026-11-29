// Command mobile builds the phone app's icons and splash screens from
// packaging/icons/longarm-app.png - the Longarm icon drawn full-bleed (the
// robot on a gradient that fills the square; packaging/icons/README.md).
// The phones cut the corners themselves (iOS's rounded square, Android's
// mask), so the drawing is shrunk onto its own background, extended, to
// stay clear of them. Run it from the repository root after changing the
// master and commit what it writes:
//
//	go run ./packaging/icons/mobile
//
// The splash screens and the loader page (mobile/app/www) are the icon on
// the colour of ic_launcher_background.xml.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"

	"github.com/nfnt/resize"
)

const (
	ios     = "mobile/app/ios/App/App/Assets.xcassets"
	android = "mobile/app/android/app/src/main/res"
)

// Android's densities: the launcher icon (48 dp) and the adaptive layer
// (108 dp) in pixels.
var densities = []struct {
	dir      string
	icon, fg int
}{
	{"mdpi", 48, 108}, {"hdpi", 72, 162}, {"xhdpi", 96, 216}, {"xxhdpi", 144, 324}, {"xxxhdpi", 192, 432},
}

// The splash screens Capacitor shows while the app starts (their sizes).
var splashes = []struct {
	dir  string
	w, h int
}{
	{"drawable", 480, 320},
	{"drawable-land-mdpi", 480, 320}, {"drawable-land-hdpi", 800, 480}, {"drawable-land-xhdpi", 1280, 720},
	{"drawable-land-xxhdpi", 1600, 960}, {"drawable-land-xxxhdpi", 1920, 1280},
	{"drawable-port-mdpi", 320, 480}, {"drawable-port-hdpi", 480, 800}, {"drawable-port-xhdpi", 720, 1280},
	{"drawable-port-xxhdpi", 960, 1600}, {"drawable-port-xxxhdpi", 1280, 1920},
}

func main() {
	f, err := os.Open(filepath.Join("packaging", "icons", "longarm-app.png"))
	if err != nil {
		log.Fatal(err)
	}
	master, err := png.Decode(f)
	f.Close()
	if err != nil {
		log.Fatal(err)
	}
	bg := corners(master)

	// iOS: one 1024 px icon, opaque (the system rounds it); the drawing at
	// 84 %: the check card held up clears the rounded corner
	write(filepath.Join(ios, "AppIcon.appiconset", "AppIcon-512@2x.png"), opaque(extend(master, 1024, 1024, 0.84)))
	splash := tile(master)
	for _, name := range []string{"splash-2732x2732.png", "splash-2732x2732-1.png", "splash-2732x2732-2.png"} {
		write(filepath.Join(ios, "Splash.imageset", name), onSplash(splash, bg, 2732, 2732))
	}

	// Android: the old launchers' square and round icons, and the adaptive
	// icon's layer (the launcher shows its middle 72 of 108 dp, often as a
	// circle: the check card held up, the drawing's far corner, stays inside
	// it at 48 % of the layer)
	for _, d := range densities {
		dir := filepath.Join(android, "mipmap-"+d.dir)
		write(filepath.Join(dir, "ic_launcher.png"), mask(extend(master, d.icon, d.icon, 0.84), 0.2))
		write(filepath.Join(dir, "ic_launcher_round.png"), mask(extend(master, d.icon, d.icon, 0.72), 0.5))
		write(filepath.Join(dir, "ic_launcher_foreground.png"), opaque(extend(master, d.fg, d.fg, 0.48)))
	}
	for _, s := range splashes {
		write(filepath.Join(android, s.dir, "splash.png"), onSplash(splash, bg, s.w, s.h))
	}
	writeColor(filepath.Join(android, "values", "ic_launcher_background.xml"), bg.mean())

	// the loader page (mobile/app/www) that follows the splash: the same icon
	write(filepath.Join("mobile", "app", "www", "logo.png"), resize.Resize(256, 256, splash, resize.Lanczos3))
}

// gradient: the master's background, from its four corners.
type gradient [4]color.NRGBA // top-left, top-right, bottom-left, bottom-right

func corners(img image.Image) gradient {
	b := img.Bounds()
	avg := func(x0, y0 int) color.NRGBA {
		var r, g, bl, n int
		for y := y0; y < y0+24; y++ {
			for x := x0; x < x0+24; x++ {
				c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				r, g, bl, n = r+int(c.R), g+int(c.G), bl+int(c.B), n+1
			}
		}
		return color.NRGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255}
	}
	return gradient{avg(b.Min.X+4, b.Min.Y+4), avg(b.Max.X-28, b.Min.Y+4), avg(b.Min.X+4, b.Max.Y-28), avg(b.Max.X-28, b.Max.Y-28)}
}

func (g gradient) at(u, v float64) color.NRGBA {
	mix := func(i int) uint8 {
		ch := func(c color.NRGBA) float64 { return float64([]uint8{c.R, c.G, c.B}[i]) }
		top := ch(g[0])*(1-u) + ch(g[1])*u
		bot := ch(g[2])*(1-u) + ch(g[3])*u
		return uint8(math.Round(top*(1-v) + bot*v))
	}
	return color.NRGBA{mix(0), mix(1), mix(2), 255}
}

func (g gradient) mean() color.NRGBA { return g.at(0.5, 0.5) }

// extend: a w x h canvas with the master at scale of its shorter side in
// the middle and its edges carried out to the canvas's (each pixel outside
// takes the nearest one of the drawing's edge: its background is a smooth
// gradient, so no seam shows).
func extend(master image.Image, w, h int, scale float64) *image.NRGBA {
	side := int(math.Round(scale * float64(min(w, h))))
	art := resize.Resize(uint(side), uint(side), master, resize.Lanczos3)
	ox, oy := (w-side)/2, (h-side)/2
	clamp := func(v int) int { return max(0, min(side-1, v)) }
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(art.At(clamp(x-ox), clamp(y-oy))).(color.NRGBA)
			c.A = 255
			out.SetNRGBA(x, y, c)
		}
	}
	return out
}

// mask: a rounded square (radius as a part of the side; 0.5: a circle),
// antialiased, transparent outside.
func mask(img *image.NRGBA, radius float64) *image.NRGBA {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	r := radius * math.Min(w, h)
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			dx := math.Max(0, math.Max(r-px, px-(w-r)))
			dy := math.Max(0, math.Max(r-py, py-(h-r)))
			a := math.Max(0, math.Min(1, r-math.Hypot(dx, dy)+0.5))
			c := img.NRGBAAt(x, y)
			c.A = uint8(math.Round(float64(c.A) * a))
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func opaque(img *image.NRGBA) image.Image {
	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Bounds(), img, image.Point{}, draw.Src)
	return out
}

// tile: the icon as the splash shows it, a rounded square.
func tile(master image.Image) *image.NRGBA {
	return mask(extend(master, 1024, 1024, 0.84), 0.225)
}

// onSplash: the icon in the middle of a w x h screen of its background,
// a quarter of the shorter side.
func onSplash(icon *image.NRGBA, bg gradient, w, h int) image.Image {
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	c := bg.mean()
	draw.Draw(out, out.Bounds(), &image.Uniform{color.RGBA{c.R, c.G, c.B, 255}}, image.Point{}, draw.Src)
	side := min(w, h) / 4
	small := resize.Resize(uint(side), uint(side), icon, resize.Lanczos3)
	at := image.Pt((w-side)/2, (h-side)/2)
	draw.Draw(out, image.Rectangle{at, at.Add(image.Pt(side, side))}, small, image.Point{}, draw.Over)
	return out
}

func write(path string, img image.Image) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote", path)
}

func writeColor(path string, c color.NRGBA) {
	xml := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<resources>\n    <color name=\"ic_launcher_background\">#%02X%02X%02X</color>\n</resources>\n", c.R, c.G, c.B)
	if err := os.WriteFile(path, []byte(xml), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote", path)
}
