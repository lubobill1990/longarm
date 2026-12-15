//go:build darwin

package desktopsvc

import (
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgentPlist(t *testing.T) {
	p := agentPlistXML("/usr/local/bin/long&armd")
	for _, want := range []string{
		"<string>" + AgentLabel + "</string>",
		"<string>/usr/local/bin/long&amp;armd</string>",
		"<string>desktop-agent</string>",
		"<key>LimitLoadToSessionType</key><string>Aqua</string>",
		"<key>KeepAlive</key><true/>",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("plist lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "UserName") {
		t.Error("a LaunchAgent runs as the session's user: no UserName")
	}
}

func TestPeerListener(t *testing.T) {
	// A short path: unix socket paths are limited to 104 bytes.
	dir, err := os.MkdirTemp("/tmp", "la")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	for _, allow := range []bool{true, false} {
		sock := filepath.Join(dir, "s")
		os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		seen := make(chan uint32, 1)
		pl := &peerListener{Listener: ln, allow: func(uid uint32) bool { seen <- uid; return allow },
			log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		go func() {
			if c, err := pl.Accept(); err == nil {
				c.Write([]byte("ok"))
				c.Close()
			}
		}()
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		if uid, err := peerUID(c); err != nil || uid != uint32(os.Getuid()) {
			t.Fatalf("peerUID = %d, %v; want %d", uid, err, os.Getuid())
		}
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		b, _ := io.ReadAll(c)
		c.Close()
		ln.Close()
		if got := string(b) == "ok"; got != allow {
			t.Fatalf("allow=%v: served %v", allow, got)
		}
		if uid := <-seen; uid != uint32(os.Getuid()) {
			t.Fatalf("allow asked about uid %d, want %d", uid, os.Getuid())
		}
	}
}

func TestPrivateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	os.Chmod(dir, 0o777)
	if err := privateDir(dir); err == nil {
		t.Fatal("a directory others may write was taken")
	}
}
