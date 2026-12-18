package mobile

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This phone as a worker (phone.go): what the page sees, the settings, the
// native side's events, the scripts.
func TestPhone(t *testing.T) {
	c, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	call := mapiCall(t, c)

	var st map[string]any
	if call("GET", "/mapi/phone", nil, &st); st["android"] != false || st["supported"] != false {
		t.Fatalf("before the native side says anything: %v", st)
	}
	c.SetPhone(PhoneEnv{LibDir: "/data/app/x/lib/arm64", Package: "dev.longarm.app", Model: "Mi 10S", SDK: 33})
	if call("GET", "/mapi/phone", nil, &st); st["supported"] != true || st["suggestedName"] != "mi-10s" || st["paired"] == true || st["name"] != "" {
		t.Fatalf("a new phone: %v", st)
	}
	if !strings.Contains(st["adbCommand"].(string), "/data/app/x/lib/arm64/liblongarmd.so run") {
		t.Errorf("the adb command: %v", st["adbCommand"])
	}
	c.SetPhone(PhoneEnv{LibDir: "/x", SDK: 30})
	if call("GET", "/mapi/phone", nil, &st); st["supported"] != false {
		t.Errorf("Android 11 (no WADB): %v", st)
	}
	c.SetPhone(PhoneEnv{LibDir: "/data/app/x/lib/arm64", Package: "dev.longarm.app", Model: "Mi 10S", SDK: 33})

	// settings
	if code := call("PUT", "/mapi/phone", map[string]any{"startAtBoot": true}, nil); code != http.StatusOK {
		t.Fatalf("PUT: %d", code)
	}
	call("PUT", "/mapi/phone", map[string]any{"wifiOff": true}, nil)
	if !strings.Contains(c.PhoneConf(), `"startAtBoot":true`) || !strings.Contains(c.PhoneConf(), `"wifiOff":true`) {
		t.Errorf("settings kept: %s", c.PhoneConf())
	}

	// no hub, no join: no start script; stop and leave are fine
	if _, err := c.PhoneScript("start"); err == nil {
		t.Error("a start script before joining")
	}
	if _, err := c.PhoneScript("reboot"); err == nil {
		t.Error("a script for an unknown operation")
	}
	if code := call("POST", "/mapi/phone/join", map[string]string{"name": "bad name"}, nil); code != http.StatusBadRequest {
		t.Errorf("join with a bad name: %d", code)
	}
	if code := call("POST", "/mapi/phone/join", map[string]string{"name": "mi-10s"}, nil); code != http.StatusServiceUnavailable {
		t.Errorf("join, not signed in: %d", code)
	}

	// a join code made (as POST /mapi/phone/join does): the start joins with it
	c.phoneMu.Lock()
	c.phoneJoin = &phoneJoin{hub: "hub.example.com:7443", hubName: "default", code: "ABC-DEF", fp: "ff00", name: "it's"}
	c.phoneMu.Unlock()
	s, err := c.PhoneScript("start")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`join 'hub.example.com:7443' 'ABC-DEF' --ca-fingerprint 'ff00' --name 'it'\''s'`,
		"pm grant 'dev.longarm.app' android.permission.WRITE_SECURE_SETTINGS",
		`setsid nohup "$B" run`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the start script misses %s:\n%s", want, s)
		}
	}
	c.PhoneEvent("start", "running the script", "", "", false)
	if call("GET", "/mapi/phone", nil, &st); st["joinPending"] != true || st["op"].(map[string]any)["phase"] != "running the script" {
		t.Errorf("under way: %v", st)
	}
	c.PhoneEvent("start", "", "", "started", true)
	if call("GET", "/mapi/phone", nil, &st); st["name"] != "it's" || st["hub"] != "default" || st["joinPending"] != false {
		t.Errorf("joined: %v", st)
	}
	if s, err := c.PhoneScript("start"); err != nil || strings.Contains(s, " join ") {
		t.Errorf("a start once joined: %v\n%s", err, s)
	}
	c.PhoneEvent("pair", "", "", "", true)
	if !strings.Contains(c.PhoneConf(), `"paired":true`) {
		t.Errorf("paired: %s", c.PhoneConf())
	}
	c.PhoneEvent("leave", "", "the hub said no", "", true)
	if !strings.Contains(c.PhoneConf(), `"name":"it's"`) {
		t.Errorf("a failed leave forgot the name: %s", c.PhoneConf())
	}
	c.PhoneEvent("leave", "", "", "", true)
	if strings.Contains(c.PhoneConf(), `"name"`) {
		t.Errorf("left, still named: %s", c.PhoneConf())
	}
}

// The scripts themselves, against a stand-in longarmd (where sh and
// procps-like tools are: Linux, macOS).
func TestPhoneScripts(t *testing.T) {
	for _, tool := range []string{"sh", "setsid", "pkill", "pgrep"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s here", tool)
		}
	}
	root := t.TempDir()
	lib := filepath.Join(root, "lib dir")
	os.MkdirAll(lib, 0o755)
	// the stand-in: join writes its arguments; run says it started and waits
	fake := `#!/bin/sh
case "$1" in
join) echo "$@" > "$HOME/joined" ;;
run) echo "longarmd started"; while :; do sleep 1; done ;;
leave) echo left > "$HOME/left" ;;
esac
`
	if err := os.WriteFile(filepath.Join(lib, "liblongarmd.so"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	old := phoneDataDir
	phoneDataDir = filepath.Join(root, "data dir")
	defer func() { phoneDataDir = old }()
	c, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	c.SetPhone(PhoneEnv{LibDir: lib, SDK: 33}) // no package: no pm grant
	c.phoneMu.Lock()
	c.phoneJoin = &phoneJoin{hub: "h:7443", hubName: "default", code: "C-1", fp: "aa", name: "p1"}
	c.phoneMu.Unlock()
	run := func(op string) string {
		t.Helper()
		s, err := c.PhoneScript(op)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", s)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s\nthe script:\n%s", op, err, out, s)
		}
		return string(out)
	}
	defer exec.Command("pkill", "-f", "liblongarmd.so run").Run()
	if out := run("start"); !strings.Contains(out, "started") {
		t.Fatalf("start: %s", out)
	}
	b, _ := os.ReadFile(filepath.Join(phoneDataDir, "joined"))
	if got := strings.TrimSpace(string(b)); got != "join h:7443 C-1 --ca-fingerprint aa --name p1" {
		t.Errorf("joined with %q", got)
	}
	c.PhoneEvent("start", "", "", "started", true)
	// started again: the one running goes first
	run("start")
	if out, _ := exec.Command("pgrep", "-f", "liblongarmd.so run").Output(); len(strings.Fields(string(out))) != 1 {
		t.Errorf("after a second start, running: %q", out)
	}
	if out := run("stop"); !strings.Contains(out, "stopped") {
		t.Errorf("stop: %s", out)
	}
	run("leave")
	if _, err := os.Stat(filepath.Join(phoneDataDir, "left")); err != nil {
		t.Error("leave did not run longarmd leave")
	}
}

// suggestName: a worker's name from the model.
func TestSuggestName(t *testing.T) {
	for in, want := range map[string]string{"Mi 10S": "mi-10s", "Pixel 8 Pro": "pixel-8-pro", "  ": "phone", "SM-G998B": "sm-g998b"} {
		if got := suggestName(in); got != want || !workerName.MatchString(got) {
			t.Errorf("suggestName(%q) = %q, want %q", in, got, want)
		}
	}
}

// running: longarmd answers on its port.
func TestPhoneRunning(t *testing.T) {
	ln, err := net.Listen("tcp", phoneListen)
	if err != nil {
		t.Skipf("%s is taken here: %v", phoneListen, err)
	}
	defer ln.Close()
	go func() {
		for {
			cn, err := ln.Accept()
			if err != nil {
				return
			}
			cn.Close()
		}
	}()
	c, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	var st map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && st["running"] != true {
		mapiCall(t, c)("GET", "/mapi/phone", nil, &st)
	}
	if st["running"] != true {
		t.Errorf("longarmd's port answers, running: %v", st["running"])
	}
}
