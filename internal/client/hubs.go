package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"longarm/internal/hubclient"
	"longarm/internal/platform"
	"longarm/internal/version"
)

// Several hubs (docs/multi-hub.md): every hub this machine is signed in to
// has a config dir of its own - its hub.toml, certificate, tailnet state,
// hub cache and longarm daemon. The base config dir (DefaultConfigDir) is
// the hub named "default", the one a machine signed in to before there
// were several; the others are <base>/hubs/<name>. <base>/current-hub names
// the hub commands use when no --hub, LONGARM_HUB or <worker>@<hub> says
// otherwise.
const (
	// DefaultHubName is the base config dir's hub.
	DefaultHubName = "default"
	// HubsDir below the base config dir holds the other hubs' config dirs.
	HubsDir = "hubs"
	// CurrentHubFile in the base config dir: the name of the current hub
	// (missing or empty: default).
	CurrentHubFile = "current-hub"
	// HubEnv picks the hub like --hub.
	HubEnv = "LONGARM_HUB"
)

// hubNameRE: lower-case letters, digits and dashes - no dots or colons, so
// that "<worker>@<hub>" never reads as an ad-hoc "certname@host:port".
var hubNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidHubName reports whether name can name a hub.
func ValidHubName(name string) bool { return hubNameRE.MatchString(name) }

// HubDir is the config dir of the hub named name below base.
func HubDir(base, name string) string {
	if name == "" || name == DefaultHubName {
		return base
	}
	return filepath.Join(base, HubsDir, name)
}

// HubExists reports whether the hub named name has a config dir (default
// always has one).
func HubExists(base, name string) bool {
	if name == "" || name == DefaultHubName {
		return true
	}
	st, err := os.Stat(HubDir(base, name))
	return err == nil && st.IsDir()
}

// HubProfile is one hub this machine knows.
type HubProfile struct {
	Name    string
	Dir     string
	Address string // hub.toml's address; "" = not signed in there
	Current bool
}

// ListHubs returns default and every hub below base, default first, then
// by name.
func ListHubs(base string) []HubProfile {
	cur := CurrentHub(base)
	one := func(name string) HubProfile {
		dir := HubDir(base, name)
		hc, _ := hubclient.LoadFile(dir)
		return HubProfile{Name: name, Dir: dir, Address: hc.Address, Current: name == cur}
	}
	out := []HubProfile{one(DefaultHubName)}
	ents, _ := os.ReadDir(filepath.Join(base, HubsDir))
	var names []string
	for _, e := range ents {
		if e.IsDir() && ValidHubName(e.Name()) && e.Name() != DefaultHubName {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		out = append(out, one(n))
	}
	return out
}

// HubNames returns the names ListHubs would.
func HubNames(base string) []string {
	var out []string
	for _, h := range ListHubs(base) {
		out = append(out, h.Name)
	}
	return out
}

// CurrentHub is the hub <base>/current-hub names: default when the file
// is missing, empty or names a hub that no longer exists.
func CurrentHub(base string) string {
	b, err := os.ReadFile(filepath.Join(base, CurrentHubFile))
	if err != nil {
		return DefaultHubName
	}
	name := strings.TrimSpace(string(b))
	if !ValidHubName(name) || !HubExists(base, name) {
		return DefaultHubName
	}
	return name
}

// SetCurrentHub makes name the current hub; it must exist.
func SetCurrentHub(base, name string) error {
	if !ValidHubName(name) {
		return fmt.Errorf("%q is not a hub name (lower-case letters, digits and dashes)", name)
	}
	if !HubExists(base, name) {
		return &UnknownHubError{Name: name, Known: HubNames(base)}
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	if name == DefaultHubName {
		err := os.Remove(filepath.Join(base, CurrentHubFile))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	tmp := filepath.Join(base, fmt.Sprintf("%s.%d.tmp", CurrentHubFile, os.Getpid()))
	if err := os.WriteFile(tmp, []byte(name+"\n"), 0o600); err != nil {
		return err
	}
	if err := platform.ReplaceFile(tmp, filepath.Join(base, CurrentHubFile)); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// AddHub creates the config dir of a new hub named name (never in a build
// with several hubs turned off: version.MultiHub).
func AddHub(base, name string) (string, error) {
	if !version.MultiHubOn() {
		return "", version.ErrSingleHub
	}
	if !ValidHubName(name) {
		return "", fmt.Errorf("%q is not a hub name (lower-case letters, digits and dashes, up to 32)", name)
	}
	if HubExists(base, name) {
		return "", fmt.Errorf("there is a hub named %s already (longarm hub ls)", name)
	}
	dir := HubDir(base, name)
	return dir, os.MkdirAll(dir, 0o700)
}

// UnknownHubError: no hub of that name.
type UnknownHubError struct {
	Name  string
	Known []string
}

func (e *UnknownHubError) Error() string {
	return fmt.Sprintf("no hub named %s (this machine knows: %s; add one: longarm hub add <name>)", e.Name, strings.Join(e.Known, ", "))
}

// SplitHubTarget splits "<target>@<hub>" when hub names one of base's hubs
// (DefaultHubName included); else ok is false and the argument is left
// alone (an ad-hoc "certname@host:port" has a port and never matches).
func SplitHubTarget(base, arg string) (target, hub string, ok bool) {
	i := strings.LastIndexByte(arg, '@')
	if i <= 0 || i == len(arg)-1 {
		return "", "", false
	}
	target, hub = arg[:i], arg[i+1:]
	if !ValidHubName(hub) || !HubExists(base, hub) {
		return "", "", false
	}
	return target, hub, true
}
