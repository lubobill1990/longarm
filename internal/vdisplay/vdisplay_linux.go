//go:build linux && !android

package vdisplay

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"longarm/internal/screen"
)

// Linux: a virtual display is an X server of its own - Xvfb at the
// viewer's size, with this machine's desktop session running in it - for
// an account with no desktop of its own (nobody logged in to one: a
// server, a VM). Capture and input follow it ($DISPLAY, $XAUTHORITY of
// this process). Its programs live in it: unlike a Windows virtual display
// (whose windows move to the main one) it stays when the viewer leaves
// (Persistent) and when longarmd restarts (an update: the next longarmd
// takes it over, state file), and goes when turned off.

var linuxVD struct {
	mu      sync.Mutex
	on      bool
	xvfb    int    // its process (group)
	session int    // the desktop session's process group (0: none)
	display string // ":N"
	mode    Mode
	oldEnv  [2]*string // DISPLAY, XAUTHORITY before
}

// stateDir: this account's virtual display (TMPDIR: tests).
func stateDir() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("longarm-vdisplay-%d", os.Getuid()))
}

func supported() bool {
	_, err := exec.LookPath("Xvfb")
	return err == nil && (attached() != "" || headless())
}

// headless: this account has no desktop: no X server it may use, and no
// Wayland session (XWayland's root window would show nothing anyway).
func headless() bool {
	if attached() != "" {
		return false // ours: a desktop of the viewer's, not the machine's
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return false
	}
	if m, _ := filepath.Glob(filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "wayland-*")); len(m) > 0 {
		return false
	}
	return screen.Available() != ""
}

func attached() string {
	linuxVD.mu.Lock()
	on := linuxVD.on || adoptLocked()
	linuxVD.mu.Unlock()
	if !on {
		return ""
	}
	return displayName()
}

// displayName: the virtual screen's name as screen.Displays lists it.
func displayName() string {
	if ds, err := screen.Displays(); err == nil && len(ds) > 0 {
		return ds[0].Name
	}
	return "screen"
}

func enable(m Mode) (string, error) {
	m = clamp(m)
	if attached() != "" {
		return resize(m)
	}
	if !headless() {
		return "", errors.New("this account has a desktop of its own: a second screen beside it is not supported on Linux yet")
	}
	linuxVD.mu.Lock()
	err := startLocked(m)
	linuxVD.mu.Unlock()
	if err != nil {
		return "", err
	}
	return displayName(), nil
}

// resize: Xvfb's screen has one size; the same (or turned) is fine,
// another means a new X server - and the programs in it would go: refused.
func resize(m Mode) (string, error) {
	m = clamp(m)
	linuxVD.mu.Lock()
	on, cur := linuxVD.on, linuxVD.mode
	linuxVD.mu.Unlock()
	if !on {
		return "", errors.New("no virtual display is on")
	}
	name := displayName()
	if m != cur && m != (Mode{cur.H, cur.W}) {
		return name, fmt.Errorf("the virtual display stays %dx%d (its programs would go with a new size)", cur.W, cur.H)
	}
	return name, nil
}

func disable() error {
	linuxVD.mu.Lock()
	defer linuxVD.mu.Unlock()
	if linuxVD.on || adoptLocked() {
		stopLocked()
	}
	return nil
}

func remove() error { return disable() }

func persistent() bool { return true }

func sole(bool) error { return nil } // Xvfb is the whole screen

// startLocked starts Xvfb at m and the desktop session in it.
func startLocked(m Mode) error {
	dir := stateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	auth := filepath.Join(dir, "Xauthority")
	cookie := make([]byte, 16)
	rand.Read(cookie)
	// The display number comes from Xvfb (-displayfd): the cookie is for
	// any display of this machine, the file is this account's only.
	if err := os.WriteFile(auth, xauthEntry(cookie), 0o600); err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	x := exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", fmt.Sprintf("%dx%dx24", m.W, m.H),
		"-auth", auth, "-nolisten", "tcp", "-noreset", "+extension", "GLX", "+extension", "RANDR")
	x.ExtraFiles = []*os.File{w}
	x.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var xlog bytes.Buffer
	x.Stdout, x.Stderr = &xlog, &xlog
	if err := x.Start(); err != nil {
		r.Close()
		w.Close()
		return fmt.Errorf("Xvfb: %w", err)
	}
	w.Close()
	num := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(r).ReadString('\n')
		r.Close()
		num <- strings.TrimSpace(line)
	}()
	var n string
	select {
	case n = <-num:
	case <-time.After(15 * time.Second):
	}
	if n == "" {
		x.Process.Kill()
		x.Wait()
		return fmt.Errorf("Xvfb did not start: %s", strings.TrimSpace(xlog.String()))
	}
	go x.Wait()
	display := ":" + n
	useLocked(x.Process.Pid, display, auth, m)
	if pid, err := startSession(display, auth); err != nil {
		// a screen without a desktop is still a screen (programs started with
		// its DISPLAY show there)
		fmt.Fprintf(os.Stderr, "longarm: virtual display %s: no desktop session: %v\n", display, err)
	} else {
		linuxVD.session = pid
	}
	writeStateLocked()
	return nil
}

// useLocked makes the X server this process's display.
func useLocked(pid int, display, auth string, m Mode) {
	linuxVD.oldEnv = [2]*string{envPtr("DISPLAY"), envPtr("XAUTHORITY")}
	os.Setenv("DISPLAY", display)
	os.Setenv("XAUTHORITY", auth)
	linuxVD.on, linuxVD.xvfb, linuxVD.display, linuxVD.mode = true, pid, display, m
}

// The state file: "xvfb-pid display width height session-pid", for the
// next longarmd (adoptLocked).
func writeStateLocked() {
	s := fmt.Sprintf("%d %s %d %d %d\n", linuxVD.xvfb, linuxVD.display, linuxVD.mode.W, linuxVD.mode.H, linuxVD.session)
	os.WriteFile(filepath.Join(stateDir(), "state"), []byte(s), 0o600)
}

// adoptLocked takes over a virtual display an earlier longarmd of this
// account started (still running: its Xvfb with this account's
// Xauthority).
func adoptLocked() bool {
	b, err := os.ReadFile(filepath.Join(stateDir(), "state"))
	if err != nil {
		return false
	}
	var pid, w, h, sess int
	var display string
	if _, err := fmt.Sscanf(string(b), "%d %s %d %d %d", &pid, &display, &w, &h, &sess); err != nil || pid <= 0 {
		return false
	}
	auth := filepath.Join(stateDir(), "Xauthority")
	cmd, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if !bytes.Contains(cmd, []byte("Xvfb")) || !bytes.Contains(cmd, []byte(auth)) {
		os.Remove(filepath.Join(stateDir(), "state")) // gone (a restart of the machine)
		return false
	}
	useLocked(pid, display, auth, Mode{w, h})
	linuxVD.session = sess
	return true
}

func stopLocked() {
	for _, pgid := range []int{linuxVD.session, linuxVD.xvfb} {
		if pgid > 0 {
			syscall.Kill(-pgid, syscall.SIGTERM)
		}
	}
	time.Sleep(300 * time.Millisecond)
	for _, pgid := range []int{linuxVD.session, linuxVD.xvfb} {
		if pgid > 0 {
			syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}
	restoreEnv("DISPLAY", linuxVD.oldEnv[0])
	restoreEnv("XAUTHORITY", linuxVD.oldEnv[1])
	os.Remove(filepath.Join(stateDir(), "state"))
	os.Remove(filepath.Join(stateDir(), "Xauthority"))
	linuxVD.on, linuxVD.xvfb, linuxVD.session, linuxVD.display = false, 0, 0, ""
}

func envPtr(k string) *string {
	if v, ok := os.LookupEnv(k); ok {
		return &v
	}
	return nil
}

func restoreEnv(k string, v *string) {
	if v == nil {
		os.Unsetenv(k)
	} else {
		os.Setenv(k, *v)
	}
}

// xauthEntry is one Xauthority record: FamilyWild (any host, any display
// number), MIT-MAGIC-COOKIE-1.
func xauthEntry(cookie []byte) []byte {
	var b bytes.Buffer
	field := func(p []byte) {
		binary.Write(&b, binary.BigEndian, uint16(len(p)))
		b.Write(p)
	}
	binary.Write(&b, binary.BigEndian, uint16(0xffff)) // FamilyWild
	field(nil)                                         // address
	field(nil)                                         // display number: any
	field([]byte("MIT-MAGIC-COOKIE-1"))
	field(cookie)
	return b.Bytes()
}

// xSession is a desktop session /usr/share/xsessions offers.
type xSession struct {
	name, exec, desktops string
}

// sessionPreference: lighter desktops first (they run well without a GPU,
// as on Xvfb); GNOME and KDE Plasma (X11) after.
var sessionPreference = []string{"xfce", "lxqt", "lxde", "mate", "cinnamon", "budgie", "plasma", "ubuntu-xorg", "gnome-xorg", "ubuntu", "gnome"}

// pickSession: $LONGARM_VDISPLAY_SESSION (a session's file name, or a
// command), else the first of sessionPreference installed, else any.
func pickSession(dir string) (xSession, error) {
	var all []xSession
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".desktop") {
			continue
		}
		if s := parseDesktopFile(filepath.Join(dir, e.Name())); s.exec != "" {
			all = append(all, s)
		}
	}
	if want := os.Getenv("LONGARM_VDISPLAY_SESSION"); want != "" {
		for _, s := range all {
			if s.name == want {
				return s, nil
			}
		}
		return xSession{name: "custom", exec: want}, nil
	}
	for _, p := range sessionPreference {
		for _, s := range all {
			if s.name == p || (!strings.Contains(p, "-") && strings.HasPrefix(s.name, p)) {
				return s, nil
			}
		}
	}
	if len(all) > 0 {
		return all[0], nil
	}
	return xSession{}, fmt.Errorf("no X desktop session installed (%s is empty); LONGARM_VDISPLAY_SESSION names a command", dir)
}

func parseDesktopFile(path string) xSession {
	s := xSession{name: strings.TrimSuffix(filepath.Base(path), ".desktop")}
	f, err := os.Open(path)
	if err != nil {
		return s
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	section := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		if section != "[Desktop Entry]" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "Exec":
			s.exec = v
		case "DesktopNames":
			s.desktops = strings.ReplaceAll(strings.TrimSuffix(v, ";"), ";", ":")
		case "Hidden", "NoDisplay":
			if v == "true" {
				s.exec = ""
				return s
			}
		}
	}
	return s
}

// startSession runs the desktop session on display, in a D-Bus session of
// its own, as this account; its process group.
func startSession(display, auth string) (int, error) {
	s, err := pickSession("/usr/share/xsessions")
	if err != nil {
		return 0, err
	}
	args := []string{"sh", "-c", "exec " + s.exec}
	if p, err := exec.LookPath("dbus-run-session"); err == nil {
		args = append([]string{p, "--"}, args...)
	}
	c := exec.Command(args[0], args[1:]...)
	env := []string{"DISPLAY=" + display, "XAUTHORITY=" + auth, "XDG_SESSION_TYPE=x11", "DESKTOP_SESSION=" + s.name, "XDG_SESSION_DESKTOP=" + s.name}
	if s.desktops != "" {
		env = append(env, "XDG_CURRENT_DESKTOP="+s.desktops)
	}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "XDG_SESSION_TYPE", "DESKTOP_SESSION", "XDG_SESSION_DESKTOP", "XDG_CURRENT_DESKTOP", "DBUS_SESSION_BUS_ADDRESS":
		default:
			env = append(env, kv)
		}
	}
	c.Env = env
	if home, err := os.UserHomeDir(); err == nil {
		c.Dir = home
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// what it says: next to the state (a session that does not come up says why there)
	if f, err := os.OpenFile(filepath.Join(stateDir(), "session.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		c.Stdout, c.Stderr = f, f
		defer f.Close()
	}
	if err := c.Start(); err != nil {
		return 0, fmt.Errorf("%s: %w", s.name, err)
	}
	go c.Wait()
	return c.Process.Pid, nil
}
