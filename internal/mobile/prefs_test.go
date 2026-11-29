package mobile

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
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
