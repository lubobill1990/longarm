package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"longarm/internal/client"
	"longarm/internal/pki"
	pb "longarm/proto/longarm/v1"
)

// This phone as a worker (Android; docs/android.md "The app"): longarmd
// runs as the shell user, which the app reaches through the phone's own
// wireless debugging (the native side, PhoneWorker.java, with WADB). The
// core keeps what the page shows and the native side needs - the worker's
// name and hub, the settings, the operation under way - and writes the
// shell scripts the native side runs; the page asks GET /mapi/phone. The
// binary is the app's: liblongarmd.so in its native library dir.

// PhoneEnv is what the native side says about the phone (SetPhone).
type PhoneEnv struct {
	LibDir  string // the app's native library dir: liblongarmd.so
	Package string // the app's package (pm grant)
	Model   string // the phone's model: a name to suggest
	SDK     int    // its API level: wireless debugging from 31 (WADB)
}

// phoneConf is the phone's worker as the app set it up (phone.json).
type phoneConf struct {
	Name        string `json:"name,omitempty"` // the worker's name, once it joined
	Hub         string `json:"hub,omitempty"`  // the hub (the phone's name for it) it joined
	Paired      bool   `json:"paired,omitempty"`
	StartAtBoot bool   `json:"startAtBoot,omitempty"`
	WifiOff     bool   `json:"wifiOff,omitempty"` // wireless debugging off once longarmd runs
}

// phoneOp is the native side's operation under way, or the last one.
type phoneOp struct {
	Op     string    `json:"op"` // pair, start, stop, leave
	Phase  string    `json:"phase,omitempty"`
	Error  string    `json:"error,omitempty"`
	Output string    `json:"output,omitempty"`
	Done   bool      `json:"done"`
	At     time.Time `json:"at"`
}

// phoneJoin is a join code made for the next start.
type phoneJoin struct{ hub, hubName, code, fp, name string }

// phoneDataDir is longarmd's home on the phone: the shell user's (a test's elsewhere).
var phoneDataDir = "/data/local/tmp/longarm"

const (
	phoneFile = "phone.json"
	// phoneListen is where longarmd listens by default: running when it answers.
	phoneListen = "127.0.0.1:7701"
)

func (c *Core) loadPhone() phoneConf {
	var p phoneConf
	if b, err := os.ReadFile(filepath.Join(c.dir, phoneFile)); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

func (c *Core) savePhone(p phoneConf) error {
	b, _ := json.Marshal(p)
	return os.WriteFile(filepath.Join(c.dir, phoneFile), b, 0o600)
}

// SetPhone is the native side's description of the phone (at start).
func (c *Core) SetPhone(e PhoneEnv) {
	c.phoneMu.Lock()
	defer c.phoneMu.Unlock()
	c.phoneEnv = e
}

// PhoneConf is the phone's settings, as JSON (the native side's: start at
// boot, wireless debugging off after).
func (c *Core) PhoneConf() string {
	c.phoneMu.Lock()
	defer c.phoneMu.Unlock()
	b, _ := json.Marshal(c.loadPhone())
	return string(b)
}

// SetPhonePaired records whether the app is paired with wireless debugging.
func (c *Core) SetPhonePaired(paired bool) {
	c.phoneMu.Lock()
	defer c.phoneMu.Unlock()
	p := c.loadPhone()
	p.Paired = paired
	c.savePhone(p)
}

// PhoneEvent is the native side's progress: phase, then done (with the
// error, or the script's output). A start that joined makes the name and
// hub the phone's; a leave forgets them.
func (c *Core) PhoneEvent(op, phase, errText, output string, done bool) {
	c.phoneMu.Lock()
	defer c.phoneMu.Unlock()
	c.phoneOp = &phoneOp{Op: op, Phase: phase, Error: errText, Output: output, Done: done, At: time.Now()}
	if !done || errText != "" {
		return
	}
	p := c.loadPhone()
	switch op {
	case "pair":
		p.Paired = true
	case "start":
		if j := c.phoneJoin; j != nil {
			p.Name, p.Hub = j.name, j.hubName
			c.phoneJoin = nil
		}
	case "leave":
		p.Name, p.Hub = "", ""
	}
	c.savePhone(p)
}

// shq quotes s for sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// PhoneScript is the shell script for op (start, stop, leave), run as the
// shell user. start joins first when a join code was made (POST
// /mapi/phone/join), lets the app turn wireless debugging on and off later
// (WRITE_SECURE_SETTINGS: a development permission the shell user grants),
// and starts longarmd anew, detached from the adb session (it outlives
// it and wireless debugging).
func (c *Core) PhoneScript(op string) (string, error) {
	c.phoneMu.Lock()
	defer c.phoneMu.Unlock()
	e := c.phoneEnv
	if e.LibDir == "" {
		return "", errors.New("the app did not say where longarmd is")
	}
	bin := e.LibDir + "/liblongarmd.so"
	var b strings.Builder
	fmt.Fprintf(&b, "D=%s; B=%s\nmkdir -p \"$D\" && cd \"$D\" || exit 1\nexport HOME=\"$D\"\n", shq(phoneDataDir), shq(bin))
	b.WriteString("[ -x \"$B\" ] || { echo \"no longarmd at $B\" >&2; exit 1; }\n")
	// the running one: whichever copy of the app started it (an update moves the library dir)
	const stop = "pkill -f 'liblongarmd[.]so run' 2>/dev/null; for i in 1 2 3 4 5; do pgrep -f 'liblongarmd[.]so run' >/dev/null || break; sleep 1; done\n"
	switch op {
	case "start":
		if e.Package != "" {
			fmt.Fprintf(&b, "pm grant %s android.permission.WRITE_SECURE_SETTINGS 2>/dev/null\n", shq(e.Package))
		}
		if j := c.phoneJoin; j != nil {
			b.WriteString(stop)
			fmt.Fprintf(&b, "\"$B\" join %s %s --ca-fingerprint %s --name %s </dev/null || exit 1\n", shq(j.hub), shq(j.code), shq(j.fp), shq(j.name))
		} else if c.loadPhone().Name == "" {
			return "", errors.New("this phone has not joined a hub: make a join code first")
		}
		b.WriteString(stop)
		b.WriteString("setsid nohup \"$B\" run >\"$D/longarmd.log\" 2>&1 </dev/null &\n")
		b.WriteString("for i in 1 2 3 4 5 6 7 8 9 10; do sleep 1; pgrep -f 'liblongarmd[.]so run' >/dev/null || { tail -20 \"$D/longarmd.log\" >&2; exit 1; }; grep -q 'longarmd started' \"$D/longarmd.log\" && { echo started; exit 0; }; done\n")
		b.WriteString("tail -20 \"$D/longarmd.log\" >&2; exit 1\n")
	case "stop":
		b.WriteString(stop)
		b.WriteString("pgrep -f 'liblongarmd[.]so run' >/dev/null && { echo 'longarmd did not stop' >&2; exit 1; }; echo stopped\n")
	case "leave":
		// stopped first: a running longarmd leaves through its local control
		// API, which the phone does not have (todo/android.md); then the hub
		// revokes the certificates and the data dir goes
		b.WriteString(stop)
		b.WriteString("\"$B\" leave --purge --reason 'removed in the Longarm app' </dev/null\n")
	default:
		return "", fmt.Errorf("no phone operation %q", op)
	}
	return b.String(), nil
}

// workerName: what the hub takes as a worker's name.
var workerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// suggestName makes a worker's name of the phone's model ("Mi 10S" → mi-10s).
func suggestName(model string) string {
	s := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(model), "-"), "-")
	if s == "" {
		return "phone"
	}
	return s
}

// phone is GET /mapi/phone: this phone as a worker - its settings, the
// operation under way, whether longarmd runs here and the hub sees it.
func (c *Core) phone(w http.ResponseWriter, r *http.Request) {
	c.phoneMu.Lock()
	e, p, op := c.phoneEnv, c.loadPhone(), c.phoneOp
	pending := c.phoneJoin != nil
	c.phoneMu.Unlock()
	out := map[string]any{
		"supported": e.LibDir != "" && e.SDK >= 31, "android": e.LibDir != "", "sdk": e.SDK,
		"model": e.Model, "suggestedName": suggestName(e.Model),
		"name": p.Name, "hub": p.Hub, "paired": p.Paired, "startAtBoot": p.StartAtBoot, "wifiOff": p.WifiOff,
		"joinPending": pending, "dataDir": phoneDataDir,
	}
	if op != nil {
		out["op"] = op
	}
	if cn, err := net.DialTimeout("tcp", phoneListen, 300*time.Millisecond); err == nil {
		cn.Close()
		out["running"] = true
	}
	if p.Name != "" {
		hub := p.Hub
		if hub == "" {
			hub = c.selected()
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		nodes, err := c.owned(ctx, hub, 5*time.Second)
		cancel()
		if err != nil {
			out["hubError"] = err.Error()
		}
		for _, n := range nodes {
			if n.GetName() == p.Name {
				out["node"] = json.RawMessage(mustProtoJSON(n))
			}
		}
	}
	if e.LibDir != "" {
		out["adbCommand"] = fmt.Sprintf("adb shell 'mkdir -p %[1]s && cd %[1]s && HOME=%[1]s setsid nohup %[2]s/liblongarmd.so run > longarmd.log 2>&1 < /dev/null &'", phoneDataDir, e.LibDir)
	}
	writeJSON(w, http.StatusOK, out)
}

func mustProtoJSON(n *pb.NodeInfo) []byte {
	b, err := mo.Marshal(n)
	if err != nil {
		return []byte("null")
	}
	return b
}

// putPhone is PUT /mapi/phone: the settings (startAtBoot, wifiOff).
func (c *Core) putPhone(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StartAtBoot *bool `json:"startAtBoot"`
		WifiOff     *bool `json:"wifiOff"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	c.phoneMu.Lock()
	defer c.phoneMu.Unlock()
	p := c.loadPhone()
	if req.StartAtBoot != nil {
		p.StartAtBoot = *req.StartAtBoot
	}
	if req.WifiOff != nil {
		p.WifiOff = *req.WifiOff
	}
	if err := c.savePhone(p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// phoneJoinCode is POST /mapi/phone/join {name}: a worker join code of the
// selected hub for this phone (what `longarm worker add` makes), for the
// next start's script. It joins approved and owned by the signed-in user.
func (c *Core) phoneJoinCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !workerName.MatchString(req.Name) {
		http.Error(w, "a worker's name: letters, digits, . _ - (up to 63)", http.StatusBadRequest)
		return
	}
	hubName := c.selected()
	h, err := c.session(r.Context(), hubName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	jc, err := h.Fleet().CreateWorkerCode(r.Context(), &pb.CreateWorkerCodeRequest{
		Name: req.Name, Ttl: durationpb.New(30 * time.Minute), Labels: map[string]string{"os": "android"},
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	cfg, err := client.LoadConfig(c.hubDir(hubName))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fp := ""
	if b, err := os.ReadFile(filepath.Join(c.hubDir(hubName), client.TLSDir, pki.CACertFile)); err == nil {
		if ca, err := pki.ParseCertPEM(b); err == nil {
			fp = pki.Fingerprint(ca)
		}
	}
	if fp == "" {
		http.Error(w, "the hub's CA is not on this phone", http.StatusInternalServerError)
		return
	}
	c.phoneMu.Lock()
	c.phoneJoin = &phoneJoin{hub: cfg.Hub.Address, hubName: hubName, code: jc.GetCode(), fp: fp, name: req.Name}
	c.phoneMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"name": req.Name, "expires": jc.GetExpiresAt().AsTime()})
}
