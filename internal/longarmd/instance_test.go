package longarmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"longarm/internal/version"
)

func TestInstanceNames(t *testing.T) {
	for _, ok := range []string{"work", "w2", "home-lab", "a"} {
		if !ValidInstanceName(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "admin", "Work", "-x", "a.b", "a_b", "seventeen-chars-x"} {
		if ValidInstanceName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	if InstanceServiceName("") != "longarmd" || InstanceServiceName("work") != "longarmd-work" {
		t.Fatal("service names")
	}
	if InstanceSessionTaskName("S-1-5-21-1", "") != "LongarmWorker-S-1-5-21-1" || InstanceSessionTaskName("S-1-5-21-1", "work") != "LongarmWorker-S-1-5-21-1-work" {
		t.Fatal("task names")
	}
	if InstanceWorkerName("box", "") != "box" || InstanceWorkerName("box", "work") != "box-work" {
		t.Fatal("worker names")
	}
	// a long host name (macOS runners) gives way: at most 63, no dash before the suffix
	long := "sat12-bq165-f9704958-77e6-4a44-80c1-19bed0ec09ad-1e483b0be6f6"
	if n := InstanceWorkerName(long, "work"); len(n) > 63 || !strings.HasSuffix(n, "-work") || strings.Contains(n, "--") {
		t.Fatalf("long: %q (%d)", n, len(n))
	}
	if InstanceAccountPrefix("") != "la-" || InstanceAccountPrefix("work") != "lawork-" || InstanceAccountPrefix("home-lab") != "lahome-" {
		t.Fatalf("prefixes: %q %q", InstanceAccountPrefix("work"), InstanceAccountPrefix("home-lab"))
	}
}

// A build with several hubs off (version.MultiHub) has the primary only.
func TestSetInstanceSingleHubBuild(t *testing.T) {
	defer func(v string) { version.MultiHub = v }(version.MultiHub)
	defer SetInstance("")
	version.MultiHub = "off"
	if err := SetInstance("work"); !errors.Is(err, version.ErrSingleHub) || Instance() != "" {
		t.Fatalf("SetInstance(work) with several hubs off: %v, instance %q", err, Instance())
	}
	if err := SetInstance(""); err != nil {
		t.Fatalf("the primary: %v", err)
	}
}

// An instance's data dir: the default + "-NAME"; LONGARM_DATA_DIR (the
// MSI's, the primary's) does not count, no legacy dir is adopted.
func TestInstanceDataDir(t *testing.T) {
	env := func(system bool, envDir string) dataDirEnv {
		return dataDirEnv{
			getenv: func(k string) string {
				if k == DataDirEnv && envDir != "" {
					return filepath.FromSlash(envDir)
				}
				return ""
			},
			home: filepath.FromSlash("/home/u"), system: system, sysDir: filepath.FromSlash("/var/lib/longarmd"),
			inUse: func(string) bool { return true },
		}
	}
	for _, c := range []struct {
		system bool
		envDir string
		inst   string
		want   string
	}{
		{false, "", "work", "/home/u/.longarm-work"},
		{true, "", "work", "/var/lib/longarmd-work"},
		{false, "/msi/dir", "work", "/home/u/.longarm-work"},
		{false, "/msi/dir", "", "/msi/dir"},
		{false, "", "", "/home/u/.longarm"},
	} {
		got := defaultDataDir(instanceEnv(env(c.system, c.envDir), c.inst))
		if got != filepath.FromSlash(c.want) {
			t.Errorf("system %v env %q instance %q: %s, want %s", c.system, c.envDir, c.inst, got, c.want)
		}
	}
	sys := filepath.FromSlash("/var/lib/longarmd")
	if !isInstanceDirOf(sys+"-work", sys) || isInstanceDirOf(sys+"-../x", sys) || isInstanceDirOf(sys, sys) || isInstanceDirOf(sys+"-admin", sys) {
		t.Fatal("isInstanceDirOf")
	}
}

func TestEnsureInstanceConfig(t *testing.T) {
	tmp := t.TempDir()
	registryOverride = filepath.Join(tmp, InstancesFile)
	defer func() { registryOverride = "" }()
	work, home := filepath.Join(tmp, "work"), filepath.Join(tmp, "home")
	if err := EnsureInstanceConfig(work, "work"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureInstanceConfig(home, "home"); err != nil {
		t.Fatal(err)
	}
	read := func(dir string) FileConfig {
		var fc FileConfig
		if _, err := toml.DecodeFile(filepath.Join(dir, ConfigFile), &fc); err != nil {
			t.Fatal(err)
		}
		return fc
	}
	w, h := read(work), read(home)
	if w.Instance != "work" || len(w.Listen) != 1 || !w.Update.Disabled || !w.Update.FollowBinary || !w.Toolchain.Disabled || w.Isolation.AccountPrefix != "lawork-" {
		t.Fatalf("work: %+v", w)
	}
	if len(h.Listen) != 1 || h.Listen[0] == w.Listen[0] || h.Isolation.AccountPrefix != "lahome-" {
		t.Fatalf("home %v vs work %v", h, w)
	}
	// again: nothing added twice, the port kept
	before, _ := os.ReadFile(filepath.Join(work, ConfigFile))
	if err := EnsureInstanceConfig(work, "work"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(filepath.Join(work, ConfigFile)); string(after) != string(before) {
		t.Fatalf("rewritten:\n%s", after)
	}
	rs := AllInstances()
	if len(rs) != 2 || rs[0].Name != "home" || rs[1].Port == 0 || rs[1].AccountPrefix != "lawork-" {
		t.Fatalf("registry: %+v", rs)
	}
	// another instance's dir, a clashing prefix, per-user without a prefix
	if err := EnsureInstanceConfig(work, "home"); err == nil || !strings.Contains(err.Error(), "instance work's") {
		t.Fatalf("other's dir: %v", err)
	}
	clash := filepath.Join(tmp, "clash")
	os.MkdirAll(clash, 0o700)
	os.WriteFile(filepath.Join(clash, ConfigFile), []byte("[isolation]\naccount_prefix = \"lawork-\"\n"), 0o600)
	if err := EnsureInstanceConfig(clash, "clash"); err == nil || !strings.Contains(err.Error(), "instance work's too") {
		t.Fatalf("clash: %v", err)
	}
	pu := filepath.Join(tmp, "pu")
	os.MkdirAll(pu, 0o700)
	os.WriteFile(filepath.Join(pu, ConfigFile), []byte("[isolation]\nmode = \"per-user\"\n"), 0o600)
	if err := EnsureInstanceConfig(pu, "pu"); err == nil || !strings.Contains(err.Error(), "account_prefix") {
		t.Fatalf("per-user without a prefix: %v", err)
	}
	// SetIsolation adds the mode into the instance's own [isolation]
	if err := SetIsolation(home, "per-user"); err != nil {
		t.Fatal(err)
	}
	if h := read(home); h.Isolation.Mode != "per-user" || h.Isolation.AccountPrefix != "lahome-" {
		t.Fatalf("per-user: %+v", h.Isolation)
	}
	// run modes
	if err := RecordInstanceRun("work", "service", "longarmd-work", ""); err != nil {
		t.Fatal(err)
	}
	for _, r := range AllInstances() {
		if r.Name == "work" && (r.RunMode != "service" || r.Service != "longarmd-work") {
			t.Fatalf("run mode: %+v", r)
		}
	}
	if err := RemoveInstance(registryOverride, "work"); err != nil || len(AllInstances()) != 1 {
		t.Fatalf("remove: %v %+v", err, AllInstances())
	}
}

func TestFreePort(t *testing.T) {
	p, err := freePort(map[int]bool{7703: true}, func(p int) bool { return p != 7704 })
	if err != nil || p != 7705 {
		t.Fatalf("%d %v", p, err)
	}
	if _, err := freePort(nil, func(int) bool { return false }); err == nil {
		t.Fatal("no port: no error")
	}
}

// An instance restarts once the binary changed and stayed so.
func TestFollowBinary(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "longarmd")
	os.WriteFile(exe, []byte("v1"), 0o700)
	restarted := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go followBinary(ctx, exe, 20*time.Millisecond, func() { close(restarted) })
	select {
	case <-restarted:
		t.Fatal("restarted without a change")
	case <-time.After(100 * time.Millisecond):
	}
	os.WriteFile(exe, []byte("v2 longer"), 0o700)
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("no restart after the change")
	}
}

// One worker installs tools at a time.
func TestToolchainLock(t *testing.T) {
	registryOverride = filepath.Join(t.TempDir(), InstancesFile)
	defer func() { registryOverride = "" }()
	unlock, err := toolchainLock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := toolchainLock(); err == nil {
		t.Fatal("held twice")
	}
	unlock()
	unlock2, err := toolchainLock()
	if err != nil {
		t.Fatal(err)
	}
	unlock2()
}

// An instance never takes the installer's (the primary's) hub.
func TestPendingHubInstance(t *testing.T) {
	SetInstance("work")
	defer SetInstance("")
	if _, _, err := PendingHub(t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "--instance work login <hub>") {
		t.Fatalf("err = %v", err)
	}
}
