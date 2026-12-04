package mobile

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"longarm/internal/client"
)

// The phone's hubs (docs/multi-hub.md): list, add, select; status and
// sign-out act on the selected one.
func TestHubs(t *testing.T) {
	dir := t.TempDir()
	c, err := Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	call := func(method, path string, body any, out any) int {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, "http://"+c.addr+path, rd)
		req.Header.Set("X-Longarm-Token", c.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}
	type list struct {
		Hubs []hubInfo `json:"hubs"`
	}
	var l list
	if call("GET", "/mapi/hubs", nil, &l); len(l.Hubs) != 1 || l.Hubs[0].Name != "default" || !l.Hubs[0].Current {
		t.Fatalf("a fresh phone's hubs: %+v", l.Hubs)
	}
	if code := call("POST", "/mapi/hubs/add", map[string]string{"name": "Bad"}, nil); code != http.StatusBadRequest {
		t.Fatalf("add Bad: %d", code)
	}
	if code := call("POST", "/mapi/hubs/add", map[string]string{"name": "work"}, &l); code != http.StatusOK || len(l.Hubs) != 2 {
		t.Fatalf("add work: %d %+v", code, l.Hubs)
	}
	if code := call("POST", "/mapi/hubs/select", map[string]string{"name": "nope"}, nil); code != http.StatusBadRequest {
		t.Fatalf("select nope: %d", code)
	}
	call("POST", "/mapi/hubs/select", map[string]string{"name": "work"}, &l)
	if !l.Hubs[1].Current || l.Hubs[1].SignedIn {
		t.Fatalf("after select work: %+v", l.Hubs)
	}
	// work has a hub address of its own; the build's default hub is default's only
	os.WriteFile(filepath.Join(dir, client.HubsDir, "work", "hub.toml"), []byte("address = \"hub.example.com:7443\"\n"), 0o600)
	var st map[string]any
	call("GET", "/mapi/status", nil, &st)
	if st["hubName"] != "work" || st["hub"] != "hub.example.com:7443" || st["signedIn"] != false || st["hubs"] != float64(2) {
		t.Fatalf("status of work: %v", st)
	}
	// signing out of work removes it; default is shown again
	call("POST", "/mapi/signout", nil, nil)
	if client.HubExists(dir, "work") || client.CurrentHub(dir) != "default" {
		t.Fatal("sign-out of work kept it")
	}
	// a sign-in to a new hub needs its address
	if code := call("POST", "/mapi/signin", map[string]string{"hubName": "home"}, nil); code != http.StatusBadRequest {
		t.Fatalf("sign-in to home without an address: %d", code)
	}
}
