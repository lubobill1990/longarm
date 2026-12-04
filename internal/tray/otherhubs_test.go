package tray

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"longarm/internal/client"
)

type noteShell struct {
	nopShell
	mu    sync.Mutex
	notes []string
}

func (s *noteShell) Notify(title, _ string) {
	s.mu.Lock()
	s.notes = append(s.notes, title)
	s.mu.Unlock()
}

// Notifications from a hub not shown are named by it; muting applies.
func TestNotifyNamesHub(t *testing.T) {
	sh := &noteShell{}
	c := NewController(Options{LongarmConfigDir: t.TempDir(), Log: discardLog()}, sh, nil)
	notes := []Notification{{Title: "w1 is offline", Body: "since 10:00"}}
	c.notify("", notes, false)
	c.notify("work", notes, false)
	c.notify("work", notes, true)
	if !slices.Equal(sh.notes, []string{"w1 is offline", "work: w1 is offline"}) {
		t.Fatalf("notes: %q", sh.notes)
	}
}

// RunOthers keeps every other hub's daemon running and lets go of a hub
// that is shown now (or gone).
func TestRunOthers(t *testing.T) {
	defer func(d time.Duration) { othersEvery = d }(othersEvery)
	othersEvery = 50 * time.Millisecond
	work, home := HubDaemon{"work", t.TempDir()}, HubDaemon{"home", t.TempDir()}
	var mu sync.Mutex
	others := []HubDaemon{work, home}
	started := map[string]int{}
	c := NewController(Options{Log: discardLog()}, nopShell{}, nil)
	c.Others = func() []HubDaemon { mu.Lock(); defer mu.Unlock(); return slices.Clone(others) }
	c.StartIn = func(dir string) error { mu.Lock(); started[dir]++; mu.Unlock(); return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.RunOthers(ctx)
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			mu.Lock()
			done := ok()
			mu.Unlock()
			if done {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: started %v", what, started)
			}
		}
	}
	// no daemon runs here: each is started (again only after 30 s)
	waitFor("both started", func() bool { return started[work.Dir] == 1 && started[home.Dir] == 1 })
	mu.Lock()
	others = []HubDaemon{home} // work is shown now
	mu.Unlock()
	time.Sleep(10 * othersEvery)
	mu.Lock()
	others = []HubDaemon{home, work} // back among the others: followed anew
	mu.Unlock()
	waitFor("work started again", func() bool { return started[work.Dir] == 2 })
	mu.Lock()
	defer mu.Unlock()
	if started[home.Dir] != 1 {
		t.Fatalf("home started %d times", started[home.Dir])
	}
}

// Removing a hub: leave there, its daemon stops, its dir goes, default shown.
func TestTrayRemoveHub(t *testing.T) {
	cfg := t.TempDir()
	s, err := NewServer(Options{LongarmConfigDir: cfg, LongarmdDataDir: t.TempDir(), LongarmExe: "longarm", LongarmdExe: "longarmd", Roles: "client"}, &fakeDesk{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var ran [][]string
	s.runCmd = func(name string, args ...string) ([]byte, error) {
		ran = append(ran, append([]string{name}, args...))
		return nil, nil
	}
	work, _ := client.AddHub(cfg, "work")
	os.MkdirAll(filepath.Join(work, client.TLSDir), 0o700)
	os.WriteFile(filepath.Join(work, client.TLSDir, "node.crt"), []byte("x"), 0o600)
	client.SetCurrentHub(cfg, "work")
	if got := s.OtherHubs(); len(got) != 0 { // default isn't signed in, work is shown
		t.Fatalf("others: %v", got)
	}
	client.SetCurrentHub(cfg, client.DefaultHubName)
	if got := s.OtherHubs(); !slices.Equal(got, []HubDaemon{{"work", work}}) {
		t.Fatalf("others: %v", got)
	}
	client.SetCurrentHub(cfg, "work")
	call := func(body string) int {
		rec := httptest.NewRecorder()
		s.hubRemove(rec, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return rec.Code
	}
	if code := call(`{"name": "default"}`); code != 400 {
		t.Fatalf("remove default: %d", code)
	}
	if code := call(`{"name": "nope"}`); code != 400 {
		t.Fatalf("remove nope: %d", code)
	}
	if code := call(`{"name": "work"}`); code != 200 {
		t.Fatalf("remove work: %d", code)
	}
	if client.HubExists(cfg, "work") || client.CurrentHub(cfg) != client.DefaultHubName {
		t.Fatal("work still there or still current")
	}
	has := func(want ...string) bool {
		return slices.ContainsFunc(ran, func(a []string) bool { return slices.Equal(a, want) })
	}
	if !has("longarm", "--config-dir", work, "leave") || !has("longarm", "--config-dir", work, "daemon", "stop") {
		t.Fatalf("ran: %q", ran)
	}
}
