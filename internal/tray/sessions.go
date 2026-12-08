package tray

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"

	"longarm/internal/uipage"
)

// The Sessions window (docs/agent-sessions-ui.md section 5): the web UI's
// /sessions page, told what to show by its location hash
// (worker=..&agent=..&key=..&session=..&create=1; `longarm ui open
// sessions` also job=..).

// SessionsPath is the Sessions window's page.
const SessionsPath = uipage.SessionsPath

// validKey: a session key (<worker>/<agent>/<id>, <worker>/session/<name>).
var validKey = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)

// sessionsTarget is what the Sessions window opens at (all optional): a
// worker and agent to filter by, a session's key, or a Longarm session of
// the worker - its terminal (create: a shell of that name when there is
// none, as longarm attach starts one).
type sessionsTarget struct {
	Worker, Agent, Key, Session string
	Create                      bool
}

// hash is the page's location hash (without "#") for the target; false
// when a value is not valid.
func (t sessionsTarget) hash() (string, bool) {
	if t.Worker != "" && !validWorker(t.Worker) || t.Agent != "" && t.Agent != "claude" && t.Agent != "copilot" ||
		t.Key != "" && !validKey.MatchString(t.Key) || t.Session != "" && (t.Worker == "" || !validWorker(t.Session)) {
		return "", false
	}
	q := url.Values{}
	for _, kv := range [][2]string{{"worker", t.Worker}, {"agent", t.Agent}, {"key", t.Key}, {"session", t.Session}} {
		if kv[1] != "" {
			q.Set(kv[0], kv[1])
		}
	}
	if t.Create && t.Session != "" {
		q.Set("create", "1")
	}
	return q.Encode(), true
}

// openSeq numbers the opens (the hash's nonce).
var openSeq atomic.Int64

// sessionsOpen opens the Sessions window at the target: the shell's window
// (OpenSessions), else the default browser.
func (s *Server) sessionsOpen(w http.ResponseWriter, r *http.Request) {
	var body sessionsTarget
	if !readBody(w, r, &body) {
		return
	}
	hash, ok := body.hash()
	if !ok {
		httpError(w, http.StatusBadRequest, "bad worker, agent, key or session")
		return
	}
	if body.Session != "" {
		// a nonce: the same terminal asked for again (Attach twice) is a new
		// hash, so the open window hears it (hashchange) and shows it
		hash += "&n=" + strconv.FormatInt(time.Now().Unix(), 36) + strconv.FormatInt(openSeq.Add(1), 36)
	}
	if s.OpenSessions != nil {
		s.OpenSessions(hash)
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	if err := s.openURL(s.SessionsURL(hash, true)); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// SessionsURL is the Sessions page with the location hash; fresh: with a
// one-time bootstrap code (a new window or browser), else for a window
// that already has the session cookie (only the hash changes: no reload).
func (s *Server) SessionsURL(hash string, fresh bool) string {
	u := "http://" + s.Addr() + SessionsPath
	if fresh {
		u = s.URL(SessionsPath)
	}
	if hash != "" {
		u += "#" + hash
	}
	return u
}

// windowActions: what the Sessions window's title bar asks of it (its page
// draws the bar: the window is frameless).
var windowActions = map[string]bool{"minimise": true, "toggle-maximise": true, "close": true}

// sessionsWindow: GET the window's state ({"maximised"}: the bar's
// maximise or restore button); POST {"action"} one of windowActions, then
// the state. 404 without the shell's window (a browser has its own bar).
func (s *Server) sessionsWindow(w http.ResponseWriter, r *http.Request) {
	var body struct{ Action string }
	if r.Method == http.MethodPost {
		if !readBody(w, r, &body) {
			return
		}
		if !windowActions[body.Action] {
			httpError(w, http.StatusBadRequest, "action: minimise, toggle-maximise or close")
			return
		}
	}
	if s.SessionsWindow == nil {
		httpError(w, http.StatusNotFound, "no Sessions window")
		return
	}
	maximised, ok := s.SessionsWindow(body.Action)
	if !ok { // not opened yet: nothing to act on
		httpError(w, http.StatusNotFound, "no Sessions window")
		return
	}
	writeJSON(w, map[string]bool{"maximised": maximised})
}
