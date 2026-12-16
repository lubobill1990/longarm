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
// (keys deskPrivacy:<hub>/<worker>, deskLock:<hub>/<worker>: "1" or "0"):
// OpenDesktop starts the next session with them, so privacy mode is on
// before the first picture - not turned on after the worker's screen was
// already visible there.
func deskOptionKeys(hub, worker string) (privacy, lock string) {
	id := hub + "/" + worker
	return "deskPrivacy:" + id, "deskLock:" + id
}

// savedDesktopOptions: the remembered options of worker (nil: none).
func (c *Core) savedDesktopOptions(hub, worker string) *pb.DesktopOptions {
	c.prefsMu.Lock()
	p := c.loadPrefs()
	c.prefsMu.Unlock()
	kp, kl := deskOptionKeys(hub, worker)
	var o *pb.DesktopOptions
	for k, set := range map[string]func(*pb.DesktopOptions, bool){
		kp: func(o *pb.DesktopOptions, on bool) { o.Privacy = &on },
		kl: func(o *pb.DesktopOptions, on bool) { o.LockOnLeave = &on },
	} {
		if v, ok := p[k]; ok {
			if o == nil {
				o = &pb.DesktopOptions{}
			}
			set(o, v == "1")
		}
	}
	return o
}

// rememberDesktopOptions keeps the privacy options the worker reports in force.
func (c *Core) rememberDesktopOptions(hub, worker string, o *pb.DesktopOptions) {
	if o == nil || (o.Privacy == nil && o.LockOnLeave == nil) {
		return
	}
	c.prefsMu.Lock()
	defer c.prefsMu.Unlock()
	p := c.loadPrefs()
	kp, kl := deskOptionKeys(hub, worker)
	b := func(on bool) string {
		if on {
			return "1"
		}
		return "0"
	}
	changed := false
	if o.Privacy != nil && p[kp] != b(*o.Privacy) {
		p[kp], changed = b(*o.Privacy), true
	}
	if o.LockOnLeave != nil && p[kl] != b(*o.LockOnLeave) {
		p[kl], changed = b(*o.LockOnLeave), true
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
	if slices.Contains(can, "privacy") {
		out.Privacy = o.Privacy
	}
	if slices.Contains(can, "lock_on_leave") {
		out.LockOnLeave = o.LockOnLeave
	}
	return out
}
