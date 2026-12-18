package mobile

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	pb "longarm/proto/longarm/v1"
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

// The privacy options of the remote desktop last in force on a worker
// (keys deskPrivacy:<hub>/<worker>, deskLock:..., deskDark:...: "1" or
// "0"): OpenDesktop starts the next session with them, so privacy mode
// (or the monitors off) is in force before the first picture - not
// turned on after the worker's screen was already visible there.
var deskOptionPrefs = []struct {
	prefix, can string
	field       func(*pb.DesktopOptions) **bool
}{
	{"deskPrivacy:", "privacy", func(o *pb.DesktopOptions) **bool { return &o.Privacy }},
	{"deskLock:", "lock_on_leave", func(o *pb.DesktopOptions) **bool { return &o.LockOnLeave }},
	{"deskDark:", "screen_off", func(o *pb.DesktopOptions) **bool { return &o.ScreenOff }},
}

// savedDesktopOptions: the remembered options of worker (nil: none).
func (c *Core) savedDesktopOptions(hub, worker string) *pb.DesktopOptions {
	c.prefsMu.Lock()
	p := c.loadPrefs()
	c.prefsMu.Unlock()
	var o *pb.DesktopOptions
	for _, k := range deskOptionPrefs {
		if v, ok := p[k.prefix+hub+"/"+worker]; ok {
			if o == nil {
				o = &pb.DesktopOptions{}
			}
			on := v == "1"
			*k.field(o) = &on
		}
	}
	return o
}

// rememberDesktopOptions keeps the privacy options the worker reports in force.
func (c *Core) rememberDesktopOptions(hub, worker string, o *pb.DesktopOptions) {
	if o == nil {
		return
	}
	c.prefsMu.Lock()
	defer c.prefsMu.Unlock()
	p := c.loadPrefs()
	changed := false
	for _, k := range deskOptionPrefs {
		on := *k.field(o)
		if on == nil {
			continue
		}
		v := "0"
		if *on {
			v = "1"
		}
		if key := k.prefix + hub + "/" + worker; p[key] != v {
			p[key], changed = v, true
		}
	}
	if changed {
		data, _ := json.Marshal(p)
		os.WriteFile(filepath.Join(c.dir, prefsFile), data, 0o600)
	}
}

// supportedPrivacy is o's privacy options the worker can do (its
// DesktopStarted.can): one that can't reports privacy off, which must not
// overwrite what a worker that can was left with.
func supportedPrivacy(o *pb.DesktopOptions, can []string) *pb.DesktopOptions {
	if o == nil {
		return nil
	}
	out := &pb.DesktopOptions{}
	for _, k := range deskOptionPrefs {
		if slices.Contains(can, k.can) {
			*k.field(out) = *k.field(o)
		}
	}
	return out
}
