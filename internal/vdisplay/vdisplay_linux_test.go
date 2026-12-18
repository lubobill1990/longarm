//go:build linux && !android

package vdisplay

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestPickSession(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("ubuntu.desktop", "[Desktop Entry]\nName=Ubuntu\nExec=env GNOME_SHELL_SESSION_MODE=ubuntu /usr/bin/gnome-session --session=ubuntu\nDesktopNames=ubuntu:GNOME\n")
	write("ubuntu-xorg.desktop", "[Desktop Entry]\nExec=/usr/bin/gnome-session --session=ubuntu\nDesktopNames=ubuntu;GNOME;\n")
	write("hidden.desktop", "[Desktop Entry]\nExec=/bin/false\nHidden=true\n")
	write("notes.txt", "not a session")

	t.Setenv("LONGARM_VDISPLAY_SESSION", "")
	s, err := pickSession(dir)
	if err != nil || s.name != "ubuntu-xorg" || s.desktops != "ubuntu:GNOME" {
		t.Fatalf("GNOME on Xorg before the Wayland-first one: %+v, %v", s, err)
	}
	write("xfce.desktop", "[Desktop Entry]\nExec=startxfce4\nDesktopNames=XFCE\n[Desktop Action other]\nExec=elsewhere\n")
	if s, _ := pickSession(dir); s.name != "xfce" || s.exec != "startxfce4" {
		t.Errorf("a lighter desktop first: %+v", s)
	}
	t.Setenv("LONGARM_VDISPLAY_SESSION", "ubuntu")
	if s, _ := pickSession(dir); s.name != "ubuntu" {
		t.Errorf("the session named: %+v", s)
	}
	t.Setenv("LONGARM_VDISPLAY_SESSION", "xterm -geometry 80x24")
	if s, _ := pickSession(dir); s.exec != "xterm -geometry 80x24" {
		t.Errorf("a command: %+v", s)
	}
	t.Setenv("LONGARM_VDISPLAY_SESSION", "")
	if _, err := pickSession(t.TempDir()); err == nil {
		t.Error("a session from an empty xsessions")
	}
}

func TestXauthEntry(t *testing.T) {
	cookie := bytes.Repeat([]byte{0xab}, 16)
	b := xauthEntry(cookie)
	r := bytes.NewReader(b)
	var family uint16
	binary.Read(r, binary.BigEndian, &family)
	field := func() []byte {
		var n uint16
		binary.Read(r, binary.BigEndian, &n)
		p := make([]byte, n)
		r.Read(p)
		return p
	}
	addr, num, name, data := field(), field(), field(), field()
	if family != 0xffff || len(addr) != 0 || len(num) != 0 || string(name) != "MIT-MAGIC-COOKIE-1" || !bytes.Equal(data, cookie) || r.Len() != 0 {
		t.Errorf("entry: family %#x addr %q num %q name %q data % x, %d left", family, addr, num, name, data, r.Len())
	}
}
