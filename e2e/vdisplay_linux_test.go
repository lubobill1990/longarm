//go:build linux

package e2e

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestVirtualDisplayLinux: a Linux worker whose account has no desktop
// (no X server it may use) shows its viewer one of its own - Xvfb at the
// viewer's size with the desktop session in it (here the pattern helper:
// LONGARM_VDISPLAY_SESSION), made when the viewer connects. It stays when
// the viewer leaves and when longarmd restarts (the next one takes it
// over), input reaches it, and --virtual-display off ends it.
func TestVirtualDisplayLinux(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb is not installed (apt-get install xvfb)")
	}
	e := newEnv(t)
	tmp := filepath.Join(e.root, "tmp") // the virtual display's state: this test's
	logPath := filepath.Join(e.root, "pattern.log")
	for _, d := range []string{tmp, e.dataDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(e.dataDir, "longarmd.toml"), []byte("[access]\nowners = [\"alice\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.longarmdEnv = []string{"DISPLAY=", "XAUTHORITY=", "WAYLAND_DISPLAY=", "XDG_SESSION_TYPE=", "TMPDIR=" + tmp,
		"LONGARM_VDISPLAY_SESSION=" + bins.helper + " pattern " + logPath + " 300"}
	xvfb := func() []string { // this test's Xvfb processes
		out, _ := exec.Command("pgrep", "-f", "Xvfb.*"+tmp).Output()
		return strings.Fields(string(out))
	}
	t.Cleanup(func() {
		for _, p := range xvfb() {
			exec.Command("kill", "-9", p).Run()
		}
	})
	e.startLongarmd()
	if info := e.mustLongarm(e.client, "info", "w1"); !strings.Contains(info, `"desktop-native"`) {
		t.Skipf("this machine can't make a virtual display (a desktop of this account's?):\n%s", info)
	}

	// The first viewer: the virtual display comes, with the "desktop" on it.
	shot := func(name string, input ...string) (string, int, int, bool) {
		t.Helper()
		p := filepath.Join(e.root, name)
		args := append([]string{"desktop", "w1", "--native", "--screenshot", p}, input...)
		began := time.Now()
		r := e.longarm(e.client, args...)
		if r.code != 0 {
			t.Fatalf("%s: exit %d\n%s%s", name, r.code, r.stdout, r.stderr)
		}
		t.Logf("%s in %v: %s", name, time.Since(began).Round(time.Millisecond), strings.TrimSpace(r.stderr))
		w, h, clicked, ok := patternIn(t, p)
		return p, w, h, ok && clicked
	}
	var w, h int
	waitFor(t, "the pattern on the virtual display", 60*time.Second, func() bool {
		p, ww, hh, _ := shot("first.png")
		w, h = ww, hh
		_, _, ok, _ := patternIn(t, p)
		return ok
	})
	if w < 640 || h < 480 {
		t.Errorf("a %dx%d virtual display", w, h)
	}
	first := xvfb()
	if len(first) != 1 {
		t.Fatalf("Xvfb processes: %v, want one", first)
	}

	// Input reaches it: a click on the square turns it yellow.
	waitFor(t, "the click on the virtual display", 30*time.Second, func() bool {
		_, _, _, clicked := shot("click.png", "--input", fmt.Sprintf("click:%d,%d", w/2, h/2))
		return clicked
	})
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "click ") {
		t.Errorf("the helper logged no click:\n%s", b)
	}
	if again := xvfb(); len(again) != 1 || again[0] != first[0] {
		t.Errorf("after the viewers left: Xvfb %v, want the same %v", again, first)
	}

	// longarmd restarts (an update): the virtual display stays, the new one
	// takes it over.
	e.killLongarmd()
	e.startLongarmd()
	if _, _, _, clicked := shot("after-restart.png"); !clicked {
		t.Error("after longarmd's restart the virtual display does not show the clicked pattern")
	}
	if again := xvfb(); len(again) != 1 || again[0] != first[0] {
		t.Errorf("after longarmd's restart: Xvfb %v, want the same %v", again, first)
	}

	// Turned off: gone.
	if r := e.longarm(e.client, "desktop", "w1", "--native", "--virtual-display", "off"); r.code != 0 || !strings.Contains(r.stderr, "virtual display off") {
		t.Fatalf("--virtual-display off: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	waitFor(t, "Xvfb to go", 10*time.Second, func() bool { return len(xvfb()) == 0 })
}

// TestVirtualDisplayLinuxDesktop: the same with the machine's own desktop
// session (no LONGARM_VDISPLAY_SESSION) - a picture with something on it
// (not one colour) within 2 minutes, kept as LONGARM_E2E_VDISPLAY_DESKTOP's
// value (a path). Opt-in: it starts a whole desktop.
func TestVirtualDisplayLinuxDesktop(t *testing.T) {
	keep := os.Getenv("LONGARM_E2E_VDISPLAY_DESKTOP")
	if keep == "" {
		t.Skip("LONGARM_E2E_VDISPLAY_DESKTOP=<a path for the picture> runs it")
	}
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb is not installed")
	}
	e := newEnv(t)
	tmp := filepath.Join(e.root, "tmp")
	for _, d := range []string{tmp, e.dataDir} {
		os.MkdirAll(d, 0o700)
	}
	os.WriteFile(filepath.Join(e.dataDir, "longarmd.toml"), []byte("[access]\nowners = [\"alice\"]\n"), 0o600)
	e.longarmdEnv = []string{"DISPLAY=", "XAUTHORITY=", "WAYLAND_DISPLAY=", "XDG_SESSION_TYPE=", "TMPDIR=" + tmp, "LONGARM_VDISPLAY_SESSION="}
	e.startLongarmd()
	defer e.longarm(e.client, "desktop", "w1", "--native", "--virtual-display", "off")
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if r := e.longarm(e.client, "desktop", "w1", "--native", "--screenshot", keep); r.code != 0 {
			t.Fatalf("screenshot: exit %d\n%s%s", r.code, r.stdout, r.stderr)
		}
		if colours(t, keep) > 8 {
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(filepath.Join(tmp, fmt.Sprintf("longarm-vdisplay-%d", os.Getuid()), "session.log"))
			t.Fatalf("the desktop did not show in 2 minutes (%s); session.log:\n%s", keep, b)
		}
		time.Sleep(5 * time.Second)
	}
	t.Logf("the desktop: %s", keep)
}

// colours counts the distinct colours of a coarse grid over a picture.
func colours(t *testing.T, path string) int {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	seen := map[[3]int]bool{}
	for y := b.Min.Y; y < b.Max.Y; y += 16 {
		for x := b.Min.X; x < b.Max.X; x += 16 {
			seen[rgbAt(img, image.Pt(x, y))] = true
		}
	}
	return len(seen)
}

// patternIn looks at a screenshot of the pattern helper's picture (filling
// the screen): its size, whether the quadrants show and the square is
// clicked (yellow).
func patternIn(t *testing.T, path string) (w, h int, ok, clicked bool) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	near := func(x, y int, rgb [3]int) bool {
		got := rgbAt(img, image.Pt(b.Min.X+x, b.Min.Y+y))
		for c := 0; c < 3; c++ {
			if abs(got[c]-rgb[c]) > 48 {
				return false
			}
		}
		return true
	}
	ok = near(w/4, h/4, [3]int{255, 0, 0}) && near(3*w/4, h/4, [3]int{0, 255, 0}) &&
		near(w/4, 3*h/4, [3]int{0, 0, 255}) && near(3*w/4, 3*h/4, [3]int{255, 255, 255})
	if !ok {
		t.Logf("%s (%dx%d): not the pattern: %v %v %v %v", path, w, h, rgbAt(img, image.Pt(w/4, h/4)), rgbAt(img, image.Pt(3*w/4, h/4)),
			rgbAt(img, image.Pt(w/4, 3*h/4)), rgbAt(img, image.Pt(3*w/4, 3*h/4)))
	}
	return w, h, ok, ok && near(w/2, h/2, [3]int{255, 255, 0})
}
