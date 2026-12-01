package mobile

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"longarm/internal/client"
	"longarm/internal/hubclient"
	"longarm/internal/pki"
	pb "longarm/proto/longarm/v1"
)

// Several hubs (docs/multi-hub.md): the phone keeps the computer's layout
// below its config dir - the dir itself is the hub "default", the others
// hubs/<name> (client.HubDir) - and one connection per hub it uses. The
// selected hub (client.CurrentHub of the config dir) is the one the
// machines, sessions, terminals and desktops are of; the others stay
// connected until Reconnect.

// hubState is one hub's connection and what it knows (Core.mu).
type hubState struct {
	dialer  *client.Dialer
	cfg     *client.Config
	hub     *hubclient.Conn
	user    string                  // the signed-in user (Whoami)
	conns   map[string]*client.Conn // per worker, reused
	nodes   []*pb.NodeInfo          // the user's workers, as last listed
	nodesAt time.Time
}

func (h *hubState) drop() {
	for _, cn := range h.conns {
		cn.Close()
	}
	h.conns = map[string]*client.Conn{}
	if h.hub != nil {
		h.hub.Close()
		h.hub = nil
	}
	if h.dialer != nil {
		h.dialer.Close()
		h.dialer = nil
	}
	h.user, h.nodes = "", nil
}

// stateLocked is the named hub's state (made on first use).
func (c *Core) stateLocked(name string) *hubState {
	h := c.hubs[name]
	if h == nil {
		h = &hubState{conns: map[string]*client.Conn{}}
		c.hubs[name] = h
	}
	return h
}

// selected is the hub the app shows.
func (c *Core) selected() string { return client.CurrentHub(c.dir) }

// hubDir is the named hub's config dir.
func (c *Core) hubDir(name string) string { return client.HubDir(c.dir, name) }

// hubInfo is one hub of GET /mapi/hubs.
type hubInfo struct {
	Name     string `json:"name"`
	Address  string `json:"address,omitempty"`
	SignedIn bool   `json:"signedIn"` // has a certificate (the hub may refuse it yet)
	Current  bool   `json:"current"`
}

// listHubs is GET /mapi/hubs: every hub, default first.
func (c *Core) listHubs(w http.ResponseWriter, r *http.Request) {
	var out []hubInfo
	for _, h := range client.ListHubs(c.dir) {
		_, err := os.Stat(filepath.Join(h.Dir, client.TLSDir, pki.NodeCertFile))
		out = append(out, hubInfo{Name: h.Name, Address: h.Address, SignedIn: h.Address != "" && err == nil, Current: h.Current})
	}
	writeJSON(w, http.StatusOK, map[string]any{"hubs": out})
}

func readName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil || req.Name == "" {
		http.Error(w, "which hub? {\"name\": ...}", http.StatusBadRequest)
		return "", false
	}
	return req.Name, true
}

// selectHub is POST /mapi/hubs/select {name}: the hub the app shows.
func (c *Core) selectHub(w http.ResponseWriter, r *http.Request) {
	name, ok := readName(w, r)
	if !ok {
		return
	}
	if err := client.SetCurrentHub(c.dir, name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	c.listHubs(w, r)
}

// addHub is POST /mapi/hubs/add {name}: a new hub, not signed in yet
// (sign-in with {hubName} next).
func (c *Core) addHub(w http.ResponseWriter, r *http.Request) {
	name, ok := readName(w, r)
	if !ok {
		return
	}
	if _, err := client.AddHub(c.dir, name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	c.listHubs(w, r)
}
