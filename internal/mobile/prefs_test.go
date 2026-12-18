package mobile

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	pb "longarm/proto/longarm/v1"
)

// The theme outlives the core: a new start (a new port, the page's storage
// gone) reads it back.
func TestPrefs(t *testing.T) {
	dir := t.TempDir()
	do := func(c *Core, method, body string) map[string]string {
		t.Helper()
		req, _ := http.NewRequest(method, "http://"+c.addr+"/mapi/prefs", strings.NewReader(body))
		req.Header.Set("X-Longarm-Token", c.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s /mapi/prefs: %s", method, resp.Status)
		}
		p := map[string]string{}
		json.NewDecoder(resp.Body).Decode(&p)
		return p
	}
	c, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p := do(c, "GET", ""); len(p) != 0 {
		t.Errorf("prefs at first: %v", p)
	}
	do(c, "PUT", `{"theme":"dark","other":"x"}`)
	if p := do(c, "PUT", `{"other":""}`); p["theme"] != "dark" || p["other"] != "" {
		t.Errorf("after the merge: %v", p)
	}
	c.Stop()

	c2, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Stop()
	if p := do(c2, "GET", ""); p["theme"] != "dark" {
		t.Errorf("after a restart: %v", p)
	}
}

// The privacy options in force are kept per hub and worker and start the
// next session; reports without them keep what was there.
func TestRememberDesktopOptions(t *testing.T) {
	c := &Core{dir: t.TempDir()}
	if c.savedDesktopOptions("h", "w1") != nil {
		t.Fatal("options before any were in force")
	}
	on, off := true, false
	c.rememberDesktopOptions("h", "w1", &pb.DesktopOptions{Privacy: &on, LockOnLeave: &off})
	c.rememberDesktopOptions("h", "w1", &pb.DesktopOptions{Sound: &on})
	o := c.savedDesktopOptions("h", "w1")
	if o == nil || !o.GetPrivacy() || o.LockOnLeave == nil || o.GetLockOnLeave() {
		t.Fatalf("saved %v", o)
	}
	if c.savedDesktopOptions("h", "w2") != nil || c.savedDesktopOptions("other", "w1") != nil {
		t.Fatal("another worker or hub got them")
	}
	c.rememberDesktopOptions("h", "w1", &pb.DesktopOptions{Privacy: &off})
	if o := c.savedDesktopOptions("h", "w1"); o.GetPrivacy() {
		t.Fatalf("privacy still on: %v", o)
	}
	// the monitors off: kept the same way, only from a worker that can
	c.rememberDesktopOptions("h", "w1", supportedPrivacy(&pb.DesktopOptions{ScreenOff: &on}, []string{"screen_off"}))
	c.rememberDesktopOptions("h", "w1", supportedPrivacy(&pb.DesktopOptions{ScreenOff: &off}, []string{"privacy"}))
	if o := c.savedDesktopOptions("h", "w1"); !o.GetScreenOff() || o.GetPrivacy() {
		t.Fatalf("screen off not kept: %v", o)
	}
}
