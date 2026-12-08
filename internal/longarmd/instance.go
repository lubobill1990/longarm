package longarmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"longarm/internal/platform"
	"longarm/internal/tenancy"
	"longarm/internal/version"
)

// Worker instances (docs/multi-hub.md section 6): one machine runs several
// longarmd workers, each enrolled to another hub or another account. The
// worker without a name is the primary - the one installers set up, which
// alone updates the binary and installs toolchains. An instance NAME
// (`longarmd --instance NAME`, LONGARM_INSTANCE) derives everything else
// from its name:
//
//   - data dir: the default dir + "-NAME" (~/.longarm-NAME,
//     C:\ProgramData\Longarm\longarmd-NAME, /var/lib/longarmd-NAME); only
//     --data-dir names another (LONGARM_DATA_DIR, which the MSI sets
//     machine-wide for the primary, does not);
//   - service longarmd-NAME, session task LongarmWorker-<sid>-NAME;
//   - longarmd.toml written on first use (EnsureInstanceConfig): a listen
//     port of its own (127.0.0.1:7703 on), self-update and toolchains off
//     (it restarts when the primary updated the binary), an OS account
//     prefix of its own for per-user isolation;
//   - its worker name at sign-in: <hostname>-NAME.
//
// Instances are listed in a registry file (InstancesFile) so that ports
// and account prefixes stay apart and installers find their services.

// InstanceEnv picks the instance like --instance.
const InstanceEnv = "LONGARM_INSTANCE"

// FirstInstancePort is the first loopback port an instance listens on
// (7701 is the primary's, 7702 the admin worker's).
const FirstInstancePort = 7703

// InstancesFile is the registry of a machine's (or an account's) instances.
const InstancesFile = "instances.json"

var instanceNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,15}$`)

// ValidInstanceName reports whether name can name an instance: lower-case
// letters, digits and dashes, up to 16; never "admin" (the admin worker's
// service is longarmd-admin).
func ValidInstanceName(name string) bool {
	return instanceNameRE.MatchString(name) && name != "admin"
}

// instance is this process's instance ("" = the primary).
var instance string

// SetInstance selects the instance this process works with (before any
// default dir or name is asked for). A build with several hubs turned off
// (version.MultiHub) has the primary only.
func SetInstance(name string) error {
	if name != "" && !version.MultiHubOn() {
		return version.ErrSingleHub
	}
	if name != "" && !ValidInstanceName(name) {
		return fmt.Errorf("instance %q: lower-case letters, digits and dashes, up to 16, not \"admin\"", name)
	}
	instance = name
	return nil
}

// Instance is the instance selected ("" = the primary).
func Instance() string { return instance }

// instanceSuffix is "-NAME" for an instance, "" for the primary.
func instanceSuffix(name string) string {
	if name == "" {
		return ""
	}
	return "-" + name
}

// InstanceServiceName is the service of instance name (the primary's:
// longarmd).
func InstanceServiceName(name string) string { return DefaultServiceName + instanceSuffix(name) }

// InstanceWorkerName is the default worker name of instance name on a
// machine called host: host itself for the primary, host-NAME otherwise
// (two instances signed in to one hub need two names).
func InstanceWorkerName(host, name string) string {
	if name == "" || host == "" {
		return host
	}
	// node names are at most 63 characters: the host part gives way
	if max := 63 - 1 - len(name); len(host) > max {
		host = strings.TrimRight(host[:max], "-_.")
	}
	return host + "-" + name
}

// InstanceAccountPrefix is the default OS account prefix of instance
// name's per-user isolation: "la-" for the primary, "la<tag>-" for an
// instance, tag being up to 4 characters of its name - Windows account
// names are short (20), the prefix eats into them.
func InstanceAccountPrefix(name string) string {
	if name == "" {
		return tenancy.DefaultAccountPrefix
	}
	tag := strings.ReplaceAll(name, "-", "")
	if len(tag) > 4 {
		tag = tag[:4]
	}
	return "la" + tag + "-"
}

// registryOverride (tests): the one registry file, and the toolchain
// lock next to it.
var registryOverride string

// InstanceRecord is one instance in the registry.
type InstanceRecord struct {
	Name    string `json:"name"`
	DataDir string `json:"data_dir"`
	// Port: its loopback listen port (127.0.0.1); AccountPrefix: per-user
	// isolation's account prefix.
	Port          int    `json:"port,omitempty"`
	AccountPrefix string `json:"account_prefix,omitempty"`
	// RunMode: "service" (Service: its name), "session" (Task: the
	// scheduled task) or "" (not installed).
	RunMode string    `json:"run_mode,omitempty"`
	Service string    `json:"service,omitempty"`
	Task    string    `json:"task,omitempty"`
	User    string    `json:"user,omitempty"`
	Added   time.Time `json:"added"`
}

// InstanceRegistryPath is where the registry lives: next to the system
// data dir for root / LocalSystem and elevated administrators
// (C:\ProgramData\Longarm\instances.json, /var/lib/longarm/instances.json),
// else the account's ~/.longarm-instances.json.
func InstanceRegistryPath() string {
	if registryOverride != "" {
		return registryOverride
	}
	e := currentDataDirEnv()
	if e.sysDir != "" && (e.system || e.elevated) {
		return filepath.Join(filepath.Dir(e.sysDir), registryDirName(), InstancesFile)
	}
	return filepath.Join(e.home, ".longarm-"+InstancesFile)
}

// registryDirName: ProgramData\Longarm holds longarmd\ already; on Unix
// /var/lib/longarmd's parent gets a longarm\ dir.
func registryDirName() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "longarm"
}

// instanceRegistries are every registry this process can read: the
// machine's and the account's (ports and prefixes must stay apart across
// both).
func instanceRegistries() []string {
	if registryOverride != "" {
		return []string{registryOverride}
	}
	e := currentDataDirEnv()
	var out []string
	if e.sysDir != "" {
		out = append(out, filepath.Join(filepath.Dir(e.sysDir), registryDirName(), InstancesFile))
	}
	if e.home != "" {
		out = append(out, filepath.Join(e.home, ".longarm-"+InstancesFile))
	}
	return out
}

// LoadInstances reads the registry at path (missing: none).
func LoadInstances(path string) ([]InstanceRecord, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rs []InstanceRecord
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return rs, nil
}

// AllInstances are the instances of every registry readable here.
func AllInstances() []InstanceRecord {
	var out []InstanceRecord
	seen := map[string]bool{}
	for _, p := range instanceRegistries() {
		rs, _ := LoadInstances(p)
		for _, r := range rs {
			if k := filepath.Clean(r.DataDir); !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
	}
	return out
}

// SaveInstances writes the registry at path (atomically).
func SaveInstances(path string, rs []InstanceRecord) error {
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rs, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := platform.ReplaceFile(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// UpdateInstance applies fn to the record of instance r.Name in the
// registry at path (adding it when missing) and saves it.
func UpdateInstance(path, name string, fn func(*InstanceRecord)) error {
	rs, err := LoadInstances(path)
	if err != nil {
		return err
	}
	i := -1
	for j := range rs {
		if rs[j].Name == name {
			i = j
		}
	}
	if i < 0 {
		rs = append(rs, InstanceRecord{Name: name, Added: time.Now().UTC()})
		i = len(rs) - 1
	}
	fn(&rs[i])
	return SaveInstances(path, rs)
}

// RemoveInstance drops instance name from the registry at path.
func RemoveInstance(path, name string) error {
	rs, err := LoadInstances(path)
	if err != nil {
		return err
	}
	out := rs[:0]
	for _, r := range rs {
		if r.Name != name {
			out = append(out, r)
		}
	}
	return SaveInstances(path, out)
}

// RecordInstanceRun records how instance name runs (mode "service" with
// the service's name, "session" with the task's, "" = not installed any
// more) in the registry; the primary ("") is not recorded.
func RecordInstanceRun(name, mode, unit, user string) error {
	if name == "" {
		return nil
	}
	return UpdateInstance(InstanceRegistryPath(), name, func(r *InstanceRecord) {
		r.RunMode, r.Service, r.Task, r.User = mode, "", "", user
		switch mode {
		case "service":
			r.Service = unit
		case "session":
			r.Task = unit
		}
	})
}

// followBinary calls restart once the file at exe changed (size or
// modification time) and has stayed so for one more check - not halfway
// through its replacement; ctx ends it.
func followBinary(ctx context.Context, exe string, every time.Duration, restart func()) {
	stamp := func() string {
		st, err := os.Stat(exe)
		if err != nil {
			return "" // being swapped: look again
		}
		return fmt.Sprint(st.Size(), st.ModTime().UnixNano())
	}
	start, seen := stamp(), ""
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := stamp()
		switch {
		case now == "" || now == start:
			seen = ""
		case now == seen:
			restart()
			return
		default:
			seen = now
		}
	}
}

// ToolchainLockFile is the machine's toolchain lock, next to the
// instance registry (an account's own when it can't write there).
const ToolchainLockFile = "toolchain.lock"

// toolchainLock takes the machine's toolchain lock (non-blocking; an error:
// another worker of this machine installs tools now). The machine's file
// (C:\ProgramData\Longarm, /var/lib/longarm) when this account may write
// there, else the account's ~/.longarm-toolchain.lock; nowhere at all:
// no lock, as before instances.
func toolchainLock() (func(), error) {
	e := currentDataDirEnv()
	var paths []string
	switch {
	case registryOverride != "":
		paths = append(paths, filepath.Join(filepath.Dir(registryOverride), ToolchainLockFile))
	default:
		if e.sysDir != "" {
			paths = append(paths, filepath.Join(filepath.Dir(e.sysDir), registryDirName(), ToolchainLockFile))
		}
		if e.home != "" {
			paths = append(paths, filepath.Join(e.home, ".longarm-"+ToolchainLockFile))
		}
	}
	for _, p := range paths {
		os.MkdirAll(filepath.Dir(p), 0o755)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			continue // not this account's to write: the next
		}
		if err := platform.LockFile(f); err != nil {
			f.Close()
			return nil, err
		}
		return func() { f.Close() }, nil
	}
	return func() {}, nil
}

// isInstanceDir: dataDir's longarmd.toml says it is an instance's.
func isInstanceDir(dataDir string) bool {
	var fc FileConfig
	_, err := toml.DecodeFile(filepath.Join(dataDir, ConfigFile), &fc)
	return err == nil && fc.Instance != ""
}

// freePort is the first port from FirstInstancePort no instance uses and
// nothing listens on (127.0.0.1).
func freePort(taken map[int]bool, canListen func(int) bool) (int, error) {
	for p := FirstInstancePort; p < FirstInstancePort+200; p++ {
		if !taken[p] && canListen(p) {
			return p, nil
		}
	}
	return 0, errors.New("no free port for the instance from 7703 on: set listen in its longarmd.toml")
}

func canListenLoopback(p int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

// EnsureInstanceConfig gives instance name's data dir what an instance
// needs before it runs, signs in or is installed, and registers it: the
// dir, and in longarmd.toml (only what it doesn't say yet) a listen port of
// its own, [update] disabled + follow_binary, [toolchain] disabled and its
// own [isolation] account_prefix, which must differ from every other
// instance's. The primary ("") is left alone.
func EnsureInstanceConfig(dataDir, name string) error {
	if name == "" {
		return nil
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	if err := EnsureSystemDataDir(dataDir); err != nil {
		return err
	}
	others := map[string]InstanceRecord{}
	taken, prefixes := map[int]bool{}, map[string]string{tenancy.DefaultAccountPrefix: "the primary worker"}
	for _, r := range AllInstances() {
		if r.Name == name {
			continue
		}
		others[r.Name] = r
		taken[r.Port] = true
		if r.AccountPrefix != "" {
			prefixes[r.AccountPrefix] = "instance " + r.Name
		}
	}
	p := filepath.Join(dataDir, ConfigFile)
	var fc FileConfig
	md, err := toml.DecodeFile(p, &fc)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", p, err)
	}
	var top, add []string
	switch fc.Instance {
	case name:
	case "":
		top = append(top, fmt.Sprintf("instance = %q", name))
	default:
		return fmt.Errorf("%s is instance %s's data dir, not %s's", dataDir, fc.Instance, name)
	}
	port := 0
	if len(fc.Listen) == 0 {
		if port, err = freePort(taken, canListenLoopback); err != nil {
			return err
		}
		top = append(top, fmt.Sprintf("listen = [%q]", fmt.Sprintf("tcp://127.0.0.1:%d", port)))
	} else if _, ps, err := net.SplitHostPort(strings.TrimPrefix(fc.Listen[0], "tcp://")); err == nil {
		fmt.Sscan(ps, &port)
	}
	if !md.IsDefined("update") {
		add = append(add, "[update]\n# an instance: the primary worker updates the binary; this one restarts with it\ndisabled = true\nfollow_binary = true")
	}
	if !md.IsDefined("toolchain") {
		add = append(add, "[toolchain]\n# an instance: the primary worker installs the toolchains\ndisabled = true")
	}
	prefix := fc.Isolation.AccountPrefix
	switch {
	case prefix != "":
	case !md.IsDefined("isolation"):
		prefix = InstanceAccountPrefix(name)
		add = append(add, fmt.Sprintf("[isolation]\n# an instance's per-user accounts are its own\naccount_prefix = %q", prefix))
	case fc.Isolation.Mode == tenancy.PerUser:
		// the user's own section: say what it needs, its keys stay as they are
		return fmt.Errorf("%s: [isolation] has no account_prefix: add account_prefix = %q (an instance's accounts must not be another worker's)",
			p, InstanceAccountPrefix(name))
	}
	if who, ok := prefixes[prefix]; ok && prefix != "" {
		return fmt.Errorf("%s: account_prefix %q is %s's too: two workers' users would share OS accounts", p, prefix, who)
	}
	if len(top)+len(add) > 0 {
		old, _ := os.ReadFile(p)
		var b strings.Builder
		if len(old) == 0 {
			fmt.Fprintf(&b, "# longarmd instance %s (docs/multi-hub.md)\n", name)
		}
		for _, l := range top { // top-level keys before any table
			b.WriteString(l + "\n")
		}
		b.Write(old)
		for _, s := range add {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteString("\n")
			}
			b.WriteString("\n" + s + "\n")
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			return err
		}
	}
	reg := InstanceRegistryPath()
	return UpdateInstance(reg, name, func(r *InstanceRecord) {
		r.DataDir, r.Port, r.AccountPrefix = dataDir, port, prefix
	})
}
