package e2e

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAndroidWorker: longarmd on an Android phone, run as adb's shell user
// (docs/android.md), with this machine's longarm as the client - through a
// port adb forwards. Commands, files and an APK installed; the remote
// desktop's picture (screenrecord's H.264) against the phone's own
// screenshot; touches and keys reaching Android; and the phone's own
// screen test (internal/screen: where touches land, the phone turned).
//
// It needs a phone: LONGARM_E2E_ANDROID=<adb serial> (adb devices). It
// presses Home, opens Settings and taps the status bar.
// LONGARM_TEST_ROTATE_ACTIVITY: an activity that turns where Settings does
// not (MIUI's), for the turned-phone part.
func TestAndroidWorker(t *testing.T) {
	serial := os.Getenv("LONGARM_E2E_ANDROID")
	if serial == "" {
		t.Skip("no phone: LONGARM_E2E_ANDROID=<adb serial>")
	}
	adb := func(args ...string) (string, error) {
		out, err := exec.Command("adb", append([]string{"-s", serial}, args...)...).CombinedOutput()
		return string(out), err
	}
	mustADB := func(args ...string) string {
		t.Helper()
		out, err := adb(args...)
		if err != nil {
			t.Fatalf("adb %v: %v\n%s", args, err, out)
		}
		return out
	}
	// The phone's binaries: longarmd, and the screen package's test. An
	// x86_64 emulator's need cgo (Go links android/amd64 externally): the
	// NDK's clang, ANDROID_NDK_HOME.
	goEnv := append(os.Environ(), "GOOS=android", "GOARCH=arm64", "CGO_ENABLED=0")
	switch abi := strings.TrimSpace(mustADB("shell", "getprop", "ro.product.cpu.abi")); abi {
	case "arm64-v8a":
	case "x86_64":
		cc, err := ndkClang("x86_64-linux-android24-clang")
		if err != nil {
			t.Skipf("an x86_64 emulator: %v", err)
		}
		goEnv = append(os.Environ(), "GOOS=android", "GOARCH=amd64", "CGO_ENABLED=1", "CC="+cc)
	default:
		t.Skipf("the phone is %s", abi)
	}
	dir := t.TempDir()
	for _, b := range [][]string{
		{"build", "-o", filepath.Join(dir, "longarmd"), "../cmd/longarmd"},
		{"test", "-c", "-o", filepath.Join(dir, "screen.test"), "../internal/screen"},
	} {
		cmd := exec.Command("go", b...)
		cmd.Env = goEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", b, err, out)
		}
	}

	e := newEnv(t)
	if err := os.MkdirAll(e.dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.dataDir, "longarmd.toml"), []byte("[access]\nowners = [\"alice\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const remote = "/data/local/tmp/longarm-e2e"
	rdata := remote + "/longarmd"
	adb("shell", "pkill -f "+remote+"/bin/longarmd; rm -rf "+remote)
	mustADB("shell", "mkdir -p "+remote+"/bin "+remote+"/home")
	mustADB("push", filepath.Join(dir, "longarmd"), remote+"/bin/longarmd")
	mustADB("push", filepath.Join(dir, "screen.test"), remote+"/bin/screen.test")
	mustADB("push", e.dataDir, remote+"/")
	mustADB("shell", "chmod 755 "+remote+"/bin/*; chmod -R go-rwx "+rdata)
	mustADB("forward", fmt.Sprintf("tcp:%d", e.port), fmt.Sprintf("tcp:%d", e.port))
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := adb("shell", "tail -40 "+remote+"/longarmd.log")
			t.Logf("the phone's longarmd.log:\n%s", out)
		}
		adb("shell", "pkill -f "+remote+"/bin/longarmd")
		adb("forward", "--remove", fmt.Sprintf("tcp:%d", e.port))
		adb("shell", "rm -rf "+remote+"; cmd window user-rotation free 0; input keyevent HOME")
	})
	mustADB("shell", fmt.Sprintf("cd %[1]s; HOME=%[1]s/home nohup %[1]s/bin/longarmd run --data-dir %[2]s --listen tcp://127.0.0.1:%[3]d > longarmd.log 2>&1 &",
		remote, rdata, e.port))
	waitFor(t, "longarmd on the phone to listen", 60*time.Second, func() bool {
		_, err := adb("shell", "test -f "+rdata+"/longarmd.endpoints")
		return err == nil
	})

	info := e.mustLongarm(e.client, "info", "w1")
	for _, want := range []string{`"desktop-native"`, "android"} {
		if !strings.Contains(info, want) {
			t.Fatalf("info misses %s:\n%s", want, info)
		}
	}

	// Commands and files: what adb did, without adb.
	if out := e.mustLongarm(e.client, "exec", "w1", "--", "id", "-u"); strings.TrimSpace(out) != "2000" {
		t.Errorf("exec id -u: %q, want 2000 (shell)", out)
	}
	// an app the phone has (a user's: system ones can't be reinstalled), of one APK
	apkPath := strings.TrimSpace(mustADB("shell", `for p in $(pm list packages -3 | cut -d: -f2); do [ "$(pm path $p | wc -l)" = 1 ] && { pm path $p | cut -d: -f2; break; }; done`))
	if apkPath == "" {
		t.Fatal("no user-installed app of one APK on the phone to install again")
	}
	apk := filepath.Join(dir, "shell.apk")
	mustADB("pull", apkPath, apk)
	e.mustLongarm(e.client, "put", apk, "w1:"+remote+"/shell.apk")
	if out := e.mustLongarm(e.client, "exec", "w1", "--", "pm", "install", "-r", remote+"/shell.apk"); !strings.Contains(out, "Success") {
		t.Errorf("pm install: %s", out)
	}

	// The picture: as the phone's own screenshot, through H.264.
	mustADB("shell", "input keyevent HOME; sleep 1")
	shot := filepath.Join(dir, "shot.png")
	if r := e.longarm(e.client, "desktop", "w1", "--native", "--screenshot", shot); r.code != 0 {
		t.Fatalf("screenshot: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	phone := filepath.Join(dir, "phone.png")
	mustADB("shell", "screencap -p "+remote+"/phone.png")
	mustADB("pull", remote+"/phone.png", phone)
	if d := meanDiff(t, shot, phone); d > 12 {
		t.Errorf("the screenshot differs from the phone's by %.1f (of 255) on average (%s, %s)", d, shot, phone)
	}
	// JPEG tiles: the phone encodes H.264 only.
	if r := e.longarm(e.client, "desktop", "w1", "--native", "--codec", "jpeg", "--screenshot", filepath.Join(dir, "jpeg.png")); r.code == 0 || !strings.Contains(r.stderr, "codec") {
		t.Errorf("a JPEG viewer: exit %d\n%s", r.code, r.stderr)
	}

	// Input reaches Android, and typing does not restart the app in front.
	mustADB("shell", "am start -W -a android.settings.SETTINGS")
	focus := func() string {
		m := regexp.MustCompile(`mCurrentFocus=(.*)`).FindStringSubmatch(mustADB("shell", "dumpsys window"))
		if m == nil {
			return ""
		}
		return strings.TrimSpace(m[1])
	}
	before := focus()
	w := 0
	if m := regexp.MustCompile(`(\d+)x(\d+)`).FindStringSubmatch(mustADB("shell", "wm size")); m != nil {
		w, _ = strconv.Atoi(m[1])
	}
	if r := e.longarm(e.client, "desktop", "w1", "--native", "--screenshot", filepath.Join(dir, "input.png"),
		"--input", fmt.Sprintf("click:%d,4;key:0x2A;key:0xE04B", w/2)); r.code != 0 {
		t.Fatalf("input: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	recent := mustADB("shell", "dumpsys input")
	// (Android 15 lists only the kind: "MotionEvent, age=...")
	for _, want := range [][2]string{{"MotionEvent", "DOWN"}, {"MotionEvent", "UP"}, {"KeyEvent", "DOWN"}} {
		if !regexp.MustCompile(want[0] + `(?:\(action=` + want[1] + `\))?, age=\d{1,4}ms`).MatchString(recent) {
			t.Errorf("Android did not dispatch a %s (%s) lately", want[0], want[1])
		}
	}
	if after := focus(); after != before {
		t.Errorf("the input changed the window in front: %s, then %s", before, after)
	}

	// Only the owner: an admin certificate of somebody else is refused.
	if r := e.longarm(e.admin, "desktop", "w1", "--native", "--screenshot", filepath.Join(dir, "root.png")); r.code == 0 || !strings.Contains(r.stderr, "only the owner") {
		t.Errorf("root (an admin, not the owner): exit %d\n%s", r.code, r.stderr)
	}

	// The phone's own test: where touches land, the phone turned.
	mustADB("shell", "pkill -f "+remote+"/bin/longarmd")
	env := ""
	if a := os.Getenv("LONGARM_TEST_ROTATE_ACTIVITY"); a != "" {
		env = "LONGARM_TEST_ROTATE_ACTIVITY=" + a + " "
	}
	out, err := adb("shell", "cd "+remote+"; "+env+"bin/screen.test -test.v -test.run 'Android|AUSplitter|AndroidKeycodes'")
	if err != nil || !strings.Contains(out, "--- PASS: TestAndroidCaptureAndInput") {
		t.Errorf("the phone's screen test: %v\n%s", err, out)
	}
}

// ndkClang is the NDK's clang named so (ANDROID_NDK_HOME).
func ndkClang(name string) (string, error) {
	ndk := os.Getenv("ANDROID_NDK_HOME")
	if ndk == "" {
		return "", fmt.Errorf("no ANDROID_NDK_HOME (the NDK's clang builds for it)")
	}
	matches, _ := filepath.Glob(filepath.Join(ndk, "toolchains", "llvm", "prebuilt", "*", "bin", name+"*"))
	for _, m := range matches {
		if base := filepath.Base(m); base == name || base == name+".cmd" {
			return m, nil
		}
	}
	return "", fmt.Errorf("no %s in %s", name, ndk)
}

// meanDiff is the mean absolute difference of two pictures of the same
// size, per channel.
func meanDiff(t *testing.T, a, b string) float64 {
	t.Helper()
	load := func(p string) image.Image {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		img, err := png.Decode(f)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		return img
	}
	ia, ib := load(a), load(b)
	ba, bb := ia.Bounds(), ib.Bounds()
	if ba.Dx() != bb.Dx() || ba.Dy() != bb.Dy() {
		t.Fatalf("a %dx%d picture, the phone's is %dx%d", ba.Dx(), ba.Dy(), bb.Dx(), bb.Dy())
	}
	var sum, n float64
	for y := 0; y < ba.Dy(); y += 4 {
		for x := 0; x < ba.Dx(); x += 4 {
			pa, pb := rgbAt(ia, image.Pt(ba.Min.X+x, ba.Min.Y+y)), rgbAt(ib, image.Pt(bb.Min.X+x, bb.Min.Y+y))
			for c := 0; c < 3; c++ {
				sum += float64(abs(pa[c] - pb[c]))
				n++
			}
		}
	}
	return sum / n
}
