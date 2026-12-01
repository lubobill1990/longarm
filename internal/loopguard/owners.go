package loopguard

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Several per-user longarmd workers on one machine (worker instances,
// docs/multi-hub.md section 6) share the table: the rules keep their tags
// in the one conntrack mark, so a table per worker would clear the others'
// tags. Each worker - an owner, its instance name ("" the primary) - keeps
// its accounts in a file of StateDir; Apply and Remove replace the table
// with the union of every owner's accounts, which also keeps one worker's
// accounts from another's.

// StateDir holds the owners' account lists (tmpfs: every longarmd applies
// its own again when it starts).
var StateDir = "/run/longarm/loopguard"

// owner is this process's owner name (SetOwner).
var owner string

// SetOwner names the worker whose accounts this process applies.
func SetOwner(name string) { owner = name }

func ownerFile(dir, name string) string {
	if name == "" {
		name = "primary"
	}
	return filepath.Join(dir, "owner-"+name+".json")
}

// mergeOwners records name's users in dir (remove: forgets name) and
// returns the union of every owner's users.
func mergeOwners(dir, name string, users []User, remove bool) ([]User, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := ownerFile(dir, name)
	if remove {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	} else {
		b, err := json.Marshal(normalize(users))
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return nil, err
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var all []User
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "owner-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var us []User
		if json.Unmarshal(b, &us) == nil {
			all = append(all, us...)
		}
	}
	return normalize(all), nil
}
