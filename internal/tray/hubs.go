package tray

import (
	"net/http"
	"os"
	"strings"
	"time"

	"longarm/internal/client"
	"longarm/internal/pki"
)

// Several hubs (docs/multi-hub.md): Options.LongarmConfigDir is the base
// config dir - the hub "default", the tray's own settings and logs - and
// the hub the tray shows is longarm's current hub (client.CurrentHub, the
// same `longarm hub use` sets). The default hub is this machine's: the
// client and the worker sign in there; any other hub has the client only.
// Every signed-in hub's longarm daemon keeps running, whichever is shown.

// hubName is the hub the tray shows.
func (s *Server) hubName() string {
	if s.opts.LongarmConfigDir == "" {
		return client.DefaultHubName
	}
	return client.CurrentHub(s.opts.LongarmConfigDir)
}

// hubDir is the config dir of the hub the tray shows (daemon.addr, tls/).
func (s *Server) hubDir() string {
	return client.HubDir(s.opts.LongarmConfigDir, s.hubName())
}

// HubDir is hubDir for the shell (the controller follows its daemon).
func (s *Server) HubDir() string { return s.hubDir() }

// onDefaultHub: the shown hub is this machine's (worker and admin worker
// sign in there too).
func (s *Server) onDefaultHub() bool { return s.hubName() == client.DefaultHubName }

// OtherHubs are the hubs signed in to but not shown: the controller keeps
// their daemons running and shows their notifications (RunOthers).
func (s *Server) OtherHubs() []HubDaemon {
	if s.opts.LongarmConfigDir == "" {
		return nil
	}
	var out []HubDaemon
	for _, h := range client.ListHubs(s.opts.LongarmConfigDir) {
		if !h.Current && exists(h.Dir, client.TLSDir, pki.NodeCertFile) {
			out = append(out, HubDaemon{Name: h.Name, Dir: h.Dir})
		}
	}
	return out
}

// CurrentHubDir is the config dir of the hub shown (for the shell, which
// starts its daemon).
func CurrentHubDir(base string) string {
	return client.HubDir(base, client.CurrentHub(base))
}

// TrayHub is one hub in GET /trayapi/hubs.
type TrayHub struct {
	Name     string `json:"name"`
	Address  string `json:"address,omitempty"`
	SignedIn bool   `json:"signed_in"`
	Current  bool   `json:"current"`
}

// hubs is GET /trayapi/hubs.
func (s *Server) hubs(w http.ResponseWriter, _ *http.Request) {
	out := []TrayHub{}
	for _, h := range client.ListHubs(s.opts.LongarmConfigDir) {
		out = append(out, TrayHub{Name: h.Name, Address: h.Address, Current: h.Current,
			SignedIn: exists(h.Dir, client.TLSDir, pki.NodeCertFile)})
	}
	writeJSON(w, out)
}

// hubUse is POST /trayapi/hubs/use {name}: show another hub (and make it
// longarm's current hub); its daemon is started when it doesn't run.
func (s *Server) hubUse(w http.ResponseWriter, r *http.Request) {
	var body struct{ Name string }
	if !readBody(w, r, &body) {
		return
	}
	if s.Busy() {
		httpError(w, http.StatusConflict, "a sign-in or a role change is running")
		return
	}
	if err := client.SetCurrentHub(s.opts.LongarmConfigDir, body.Name); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.ensureDaemon()
	writeJSON(w, map[string]string{"hub": body.Name})
}

// hubAdd is POST /trayapi/hubs/add {name, hub}: a new hub, shown at once,
// and the sign-in of this machine's client there.
func (s *Server) hubAdd(w http.ResponseWriter, r *http.Request) {
	var body struct{ Name, Hub string }
	if !readBody(w, r, &body) {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if strings.TrimSpace(body.Hub) == "" {
		httpError(w, http.StatusBadRequest, "which hub? enter its address (e.g. longarm.example.com)")
		return
	}
	if s.Busy() {
		httpError(w, http.StatusConflict, "a sign-in or a role change is running")
		return
	}
	if _, err := client.AddHub(s.opts.LongarmConfigDir, body.Name); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.SetCurrentHub(s.opts.LongarmConfigDir, body.Name); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	st, code, err := s.startSignIn(body.Hub, "", nil, false)
	if err != nil {
		httpError(w, code, err.Error())
		return
	}
	writeJSON(w, st)
}

// hubRemove is POST /trayapi/hubs/remove {name}: this device leaves a hub
// other than the machine's (longarm leave revokes its sign-in there), its
// daemon stops and its config dir goes; the default hub is shown.
func (s *Server) hubRemove(w http.ResponseWriter, r *http.Request) {
	var body struct{ Name string }
	if !readBody(w, r, &body) {
		return
	}
	base := s.opts.LongarmConfigDir
	if body.Name == client.DefaultHubName || body.Name == "" {
		httpError(w, http.StatusBadRequest, "the machine's own hub is left with Sign out")
		return
	}
	if base == "" || !client.ValidHubName(body.Name) || !client.HubExists(base, body.Name) {
		httpError(w, http.StatusBadRequest, "no hub named "+body.Name)
		return
	}
	if s.Busy() {
		httpError(w, http.StatusConflict, "a sign-in or a role change is running")
		return
	}
	dir := client.HubDir(base, body.Name)
	var notes []string
	if exists(dir, client.TLSDir, pki.NodeCertFile) {
		// leave stops the daemon's use of the certificate; a hub that can't
		// be reached: the sign-in is removed here all the same (a note)
		if o, err := s.runCmd(s.opts.LongarmExe, s.longarmArgsIn(dir, "leave")[1:]...); err != nil {
			notes = append(notes, "longarm leave: "+strings.TrimSpace(string(o)+" "+err.Error()))
		}
	}
	s.runCmd(s.opts.LongarmExe, s.longarmArgsIn(dir, "daemon", "stop")[1:]...)
	if client.CurrentHub(base) == body.Name {
		_ = client.SetCurrentHub(base, client.DefaultHubName)
	}
	// the daemon's log is open until it has exited
	var err error
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if err = os.RemoveAll(dir); err == nil || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		httpError(w, http.StatusInternalServerError, "remove "+dir+": "+err.Error())
		return
	}
	s.ensureDaemon()
	writeJSON(w, map[string]any{"hub": client.CurrentHub(base), "notes": notes})
}

// ensureDaemon starts the shown hub's longarm daemon if it is signed in
// (a no-op when it runs).
func (s *Server) ensureDaemon() {
	if s.runCmd == nil || s.opts.LongarmExe == "" || !exists(s.hubDir(), client.TLSDir, pki.NodeCertFile) {
		return
	}
	go s.runCmd(s.opts.LongarmExe, s.longarmArgs("daemon", "start")[1:]...)
}
