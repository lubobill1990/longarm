package tray

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"longarm/internal/client"
	"longarm/internal/hubclient"
	"longarm/internal/signin"
)

// TestTrayHubs: the hub list, showing another hub (longarm's current hub,
// its daemon, its commands), and adding one: a sign-in of the client only.
func TestTrayHubs(t *testing.T) {
	cfg, data := t.TempDir(), t.TempDir()
	hubclient.SaveFile(cfg, hubclient.Config{Address: "hub.example.com:7443"})
	hubclient.SaveFile(data, hubclient.Config{Address: "hub.example.com:7443"})
	s, err := NewServer(Options{LongarmConfigDir: cfg, LongarmdDataDir: data, LongarmExe: "longarm", LongarmdExe: "longarmd", Roles: "client,worker"}, &fakeDesk{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var mu sync.Mutex
	var ran [][]string
	s.runCmd = func(name string, args ...string) ([]byte, error) {
		mu.Lock()
		ran = append(ran, append([]string{name}, args...))
		mu.Unlock()
		return nil, nil
	}
	signedIn := make(chan signin.Options, 1)
	s.signIn = func(_ context.Context, o signin.Options, _ signin.Events) (*signin.Result, error) {
		signedIn <- o
		return &signin.Result{}, nil
	}
	call := func(h http.HandlerFunc, body string) (int, string) {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	list := func() []TrayHub {
		_, b := call(s.hubs, "")
		var out []TrayHub
		json.Unmarshal([]byte(b), &out)
		return out
	}
	if hs := list(); len(hs) != 1 || hs[0].Name != "default" || !hs[0].Current || s.hubDir() != cfg {
		t.Fatalf("one hub: %+v", hs)
	}
	if code, _ := call(s.hubUse, `{"name": "nope"}`); code != 400 {
		t.Fatalf("use nope: %d", code)
	}

	// add: shown at once, the client (only) signs in there
	if code, b := call(s.hubAdd, `{"name": "work", "hub": "work.example.com"}`); code != 200 {
		t.Fatalf("add: %d %s", code, b)
	}
	work := client.HubDir(cfg, "work")
	if client.CurrentHub(cfg) != "work" || s.hubDir() != work {
		t.Fatalf("after add: current %s, dir %s", client.CurrentHub(cfg), s.hubDir())
	}
	select {
	case o := <-signedIn:
		d, ok := o.Client.(client.DeviceTarget)
		if o.Hub != "work.example.com" || !ok || d.ConfigDir != work || o.Worker != nil || o.AdminWorker != nil {
			t.Fatalf("sign-in: %+v", o)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no sign-in")
	}
	waitIdle(t, s)
	if tg := s.targets(nil); tg.Worker || tg.AdminWorker || !tg.Client {
		t.Fatalf("targets on another hub: %+v", tg)
	}
	if hub, _, _ := s.signinHub(); hub != "" {
		t.Fatalf("another hub's sign-in hub falls back to %q", hub)
	}
	if a := s.longarmArgs("attach", "w1"); !slices.Equal(a, []string{"longarm", "--config-dir", work, "attach", "w1"}) {
		t.Fatalf("commands: %q", a)
	}
	if code, b := call(s.hubAdd, `{"name": "work", "hub": "x.example.com"}`); code != 400 {
		t.Fatalf("add twice: %d %s", code, b)
	}

	// back to default: the machine's hub again; its daemon started when signed in
	os.MkdirAll(filepath.Join(cfg, client.TLSDir), 0o700)
	os.WriteFile(filepath.Join(cfg, client.TLSDir, "node.crt"), []byte("x"), 0o600)
	if code, b := call(s.hubUse, `{"name": "default"}`); code != 200 {
		t.Fatalf("use default: %d %s", code, b)
	}
	if s.hubDir() != cfg || !s.onDefaultHub() {
		t.Fatal("not back on default")
	}
	if hub, _, _ := s.signinHub(); hub != "hub.example.com:7443" {
		t.Fatalf("default's sign-in hub: %q", hub)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		started := slices.ContainsFunc(ran, func(a []string) bool {
			return slices.Equal(a, []string{"longarm", "--config-dir", cfg, "daemon", "start"})
		})
		mu.Unlock()
		if started {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("default's daemon not started: %q", ran)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if hs := list(); len(hs) != 2 || !hs[0].Current || !hs[0].SignedIn || hs[1].SignedIn {
		t.Fatalf("hubs: %+v", hs)
	}
}

// waitIdle waits for the sign-in to end.
func waitIdle(t *testing.T, s *Server) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); s.signin.snapshot().State == "running"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("sign-in still running")
		}
	}
}

type nopShell struct{}

func (nopShell) SetIcon([]byte)        {}
func (nopShell) SetTooltip(string)     {}
func (nopShell) Notify(string, string) {}

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// The controller follows the daemon of the hub shown.
func TestControllerFollowsHub(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	var mu sync.Mutex
	dir := a
	var started []string
	c := NewController(Options{LongarmConfigDir: a, Log: discardLog()}, nopShell{}, func() error {
		mu.Lock()
		started = append(started, dir)
		mu.Unlock()
		return nil
	})
	c.Dir = func() string { mu.Lock(); defer mu.Unlock(); return dir }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	wait := func(d string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			mu.Lock()
			ok := slices.Contains(started, d)
			mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("no daemon start for %s: %v", d, started)
			}
		}
	}
	wait(a)
	mu.Lock()
	dir = b
	mu.Unlock()
	wait(b)
}
