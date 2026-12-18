//go:build android

package screen

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The phone's test runs on a phone as the shell user (adb shell; not in
// CI): go test -c for GOOS=android, adb push, run. It
// presses Home and taps the status bar.

// dispatched says whether Android's input dispatcher handled an event like
// want (e.g. "MotionEvent(action=DOWN)") in the last 3 s. Android 15 lists
// only the kind ("MotionEvent, age=..."): that counts too.
func dispatched(t *testing.T, want string) bool {
	out, err := exec.Command("dumpsys", "input").Output()
	if err != nil {
		t.Fatal(err)
	}
	kind, action, _ := strings.Cut(want, "(")
	re := regexp.MustCompile(regexp.QuoteMeta(kind) + `(?:\(` + regexp.QuoteMeta(strings.TrimSuffix(action, ")")) + `\))?, age=(\d+)ms`)
	for _, m := range re.FindAllSubmatch(out, -1) {
		if age, _ := strconv.Atoi(string(m[1])); age < 3000 {
			return true
		}
	}
	return false
}

func focused(t *testing.T) string {
	out, _ := exec.Command("dumpsys", "window").Output()
	if m := regexp.MustCompile(`mCurrentFocus=(.*)`).FindSubmatch(out); m != nil {
		return string(m[1])
	}
	return ""
}

func TestAndroidCaptureAndInput(t *testing.T) {
	if r := Available(); r != "" {
		t.Skip(r)
	}
	ds, err := Displays()
	if err != nil || len(ds) != 1 || ds[0].W <= 0 || ds[0].H <= 0 {
		t.Fatalf("Displays: %+v, %v", ds, err)
	}
	t.Logf("display %dx%d", ds[0].W, ds[0].H)
	src, err := OpenSource(0)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	es, ok := src.(EncodedSource)
	if !ok {
		t.Fatal("the source does not encode")
	}
	w, h := ds[0].W/2&^1, ds[0].H/2&^1
	if err := es.Start(w, h, 2_000_000); err != nil {
		t.Fatal(err)
	}
	next := func(what string, key bool) []byte {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			changed, err := src.Next(500 * time.Millisecond)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			if au := es.AU(); changed && len(au) > 0 && (!key || isKeyAU(au)) {
				return au
			}
		}
		t.Fatalf("%s: no access unit", what)
		return nil
	}
	first := next("the first picture", true)
	if !strings.HasPrefix(string(first[:5]), "\x00\x00\x00\x01\x67") && !strings.HasPrefix(string(first[:4]), "\x00\x00\x01\x67") {
		t.Errorf("the first access unit does not begin with the SPS: % x", first[:8])
	}
	sps := first[4:]
	if end := startCode(sps, 0); end > 0 {
		sps = sps[:end]
	}
	if p, ok := parseSPS(unescapeRBSP(sps[1:])); !ok || p.restriction != 0 {
		t.Errorf("the SPS does not say the stream never reorders (%v, %d): % x", ok, p.restriction, sps)
	}
	start := time.Now()
	es.ForceKeyframe()
	next("a key frame asked for", true)
	t.Logf("key frame after %v", time.Since(start))

	in, err := NewInjector()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if out, _ := exec.Command("dumpsys", "input").Output(); !strings.Contains(string(out), "Longarm touch") {
		t.Error("Android has no Longarm touch device")
	}

	// Home (the middle button): the launcher comes, the picture changes.
	if err := in.Button(ButtonMiddle, true); err != nil {
		t.Fatal(err)
	}
	in.Button(ButtonMiddle, false)
	time.Sleep(800 * time.Millisecond)
	if f := focused(t); !strings.Contains(strings.ToLower(f), "launcher") && !strings.Contains(f, "home") {
		t.Errorf("after Home the focus is %s", f)
	}
	if !dispatched(t, "KeyEvent(action=DOWN)") {
		t.Error("Home was not dispatched")
	}
	next("the picture after Home", false)

	// A tap on the status bar lands where it was sent.
	touchAt(t, in, ds[0].W/2, 5)
	if !dispatched(t, "MotionEvent(action=DOWN)") || !dispatched(t, "MotionEvent(action=UP)") {
		t.Error("the tap was not dispatched")
	}
	// A drag: the finger follows.
	in.Move(200, 1200)
	in.Button(ButtonLeft, true)
	in.Move(260, 1000)
	d, _ := currentDisplay(0)
	wx, wy, _, _ := natural(d, 260, 1000) // the panel's
	if x, y, ok := cooked(t); !ok || abs(x-float64(wx)) > 2 || abs(y-float64(wy)) > 2 {
		t.Errorf("dragged to %.0f,%.0f (%v), want %d,%d (260,1000 on the display)", x, y, ok, wx, wy)
	}
	in.Button(ButtonLeft, false)
	time.Sleep(200 * time.Millisecond)
	if !dispatched(t, "MotionEvent(action=MOVE)") {
		t.Error("the drag's move was not dispatched")
	}

	// Keys and text reach Android, and do not restart the app in front (a
	// keyboard attached would: a configuration change).
	// (In Settings, with keys that do nothing there: on the launcher a
	// letter opens the search.)
	exec.Command("am", "start", "-W", "-a", "android.settings.SETTINGS").Run()
	time.Sleep(500 * time.Millisecond)
	before := focused(t)
	for _, k := range []uint16{0x2A, 0xE04B, 0xE04D} { // Shift, Left, Right
		if err := in.Key(k, true); err != nil {
			t.Fatal(err)
		}
		in.Key(k, false)
	}
	time.Sleep(time.Second)
	if !dispatched(t, "KeyEvent(action=DOWN)") {
		t.Error("the keys were not dispatched")
	}
	if after := focused(t); after != before {
		t.Errorf("typing changed the window in front: %s, then %s", before, after)
	}
	if err := in.Text("中"); err == nil {
		t.Error("typed 中")
	}

	// Turned sideways (Settings, which turns): the source is lost, the
	// display is wider than high, a touch still lands where it was sent.
	was, _ := exec.Command("cmd", "window", "user-rotation").Output()
	t.Cleanup(func() {
		mode := "free"
		if strings.Contains(string(was), "lock") {
			mode = "lock"
		}
		exec.Command("cmd", "window", "user-rotation", mode, "0").Run()
		exec.Command("input", "keyevent", "HOME").Run()
	})
	// (An app that turns: Settings, or LONGARM_TEST_ROTATE_ACTIVITY where
	// it does not, e.g. MIUI's.)
	if a := os.Getenv("LONGARM_TEST_ROTATE_ACTIVITY"); a != "" {
		exec.Command("am", "start", "-W", "-n", a).Run()
	} else {
		exec.Command("am", "start", "-W", "-a", "android.settings.SETTINGS").Run()
	}
	if err := exec.Command("cmd", "window", "user-rotation", "lock", "1").Run(); err != nil {
		t.Fatalf("cmd window user-rotation: %v", err)
	}
	time.Sleep(time.Second)
	if d, _ := currentDisplay(0); d.rot == 0 {
		t.Skip("the app shown does not turn (LONGARM_TEST_ROTATE_ACTIVITY: one that does)")
	}
	lost := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !lost; {
		_, err := src.Next(200 * time.Millisecond)
		es.AU()
		lost = err == ErrAccessLost
	}
	if !lost {
		t.Fatal("the source was not lost when the phone turned")
	}
	ds2, _ := Displays()
	if len(ds2) != 1 || ds2[0].W != ds[0].H || ds2[0].H != ds[0].W {
		t.Fatalf("turned: displays %+v", ds2)
	}
	src2, err := OpenSource(0)
	if err != nil {
		t.Fatal(err)
	}
	defer src2.Close()
	w2, h2 := src2.Size()
	if err := src2.(EncodedSource).Start(w2/2&^1, h2/2&^1, 2_000_000); err != nil {
		t.Fatal(err)
	}
	if changed, err := src2.Next(5 * time.Second); err != nil || !changed {
		t.Fatalf("turned: Next %v, %v", changed, err)
	}
	touchAt(t, in, w2-100, h2/2)
	// What the finger does is the turned screen's: from the top edge down
	// pulls the notification shade.
	in.Move(w2/2, 0)
	in.Button(ButtonLeft, true)
	for i := 1; i <= 10; i++ {
		time.Sleep(15 * time.Millisecond)
		in.Move(w2/2, h2*8*i/100)
	}
	in.Button(ButtonLeft, false)
	time.Sleep(time.Second)
	if f := focused(t); !strings.Contains(f, "NotificationShade") && !strings.Contains(f, "StatusBar") && !strings.Contains(f, "control_center") { // MIUI's
		t.Errorf("a swipe down from the top: the focus is %s, not the notification shade", f)
	}
	exec.Command("cmd", "statusbar", "collapse").Run()
	exec.Command("input", "keyevent", "BACK").Run()
}

// touchAt touches (x, y) and checks where Android's input reader put the
// finger; then lifts it.
func touchAt(t *testing.T, in Injector, x, y int) {
	t.Helper()
	in.Move(x, y)
	if err := in.Button(ButtonLeft, true); err != nil {
		t.Fatal(err)
	}
	gx, gy, ok := cooked(t)
	in.Button(ButtonLeft, false)
	// The reader has it on the panel: unturned, at the panel's resolution.
	d, _ := currentDisplay(0)
	nx, ny, _, _ := natural(d, x, y)
	if !ok || abs(gx-float64(nx)) > 2 || abs(gy-float64(ny)) > 2 {
		t.Errorf("touched %d,%d (%d,%d unturned): Android has %.1f,%.1f (%v)", x, y, nx, ny, gx, gy, ok)
	}
	time.Sleep(200 * time.Millisecond)
}

var cookedRe = regexp.MustCompile(`Last Cooked Touch: pointerCount=1\s+\[0\]: id=\d+, x=([\d.]+), y=([\d.]+)`)

// cooked is where the input reader has the Longarm touchscreen's finger.
func cooked(t *testing.T) (x, y float64, ok bool) {
	t.Helper()
	for i := 0; i < 10; i++ {
		time.Sleep(50 * time.Millisecond)
		out, _ := exec.Command("dumpsys", "input").Output()
		s := string(out)
		j := strings.LastIndex(s, ": Longarm touch")
		if j < 0 {
			continue
		}
		if m := cookedRe.FindStringSubmatch(s[j:]); m != nil {
			x, _ = strconv.ParseFloat(m[1], 64)
			y, _ = strconv.ParseFloat(m[2], 64)
			return x, y, true
		}
	}
	return 0, 0, false
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
