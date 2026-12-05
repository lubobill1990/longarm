package mobile

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// The app's preferences (the theme): a file in the core's dir. The page's
// own storage doesn't keep them - its origin, 127.0.0.1:port, has a new
// port at every start.

const prefsFile = "mobile-prefs.json"

func (c *Core) loadPrefs() map[string]string {
	p := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(c.dir, prefsFile)); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

func (c *Core) getPrefs(w http.ResponseWriter, r *http.Request) {
	c.prefsMu.Lock()
	defer c.prefsMu.Unlock()
	writeJSON(w, http.StatusOK, c.loadPrefs())
}

// putPrefs merges the keys given (an empty value removes one).
func (c *Core) putPrefs(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	c.prefsMu.Lock()
	defer c.prefsMu.Unlock()
	p := c.loadPrefs()
	for k, v := range req {
		if v == "" {
			delete(p, k)
		} else {
			p[k] = v
		}
	}
	b, _ := json.Marshal(p)
	if err := os.WriteFile(filepath.Join(c.dir, prefsFile), b, 0o600); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, ok := req[prefDeskHeight]; ok {
		c.limitsChanged(p)
	} else if _, ok := req[prefDeskKbps]; ok {
		c.limitsChanged(p)
	}
	writeJSON(w, http.StatusOK, p)
}
