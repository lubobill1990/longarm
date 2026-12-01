//go:build linux

package loopguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Supported reports whether the platform has loopback isolation (Linux).
const Supported = true

// nftPath finds the nft binary (root's PATH under systemd has /usr/sbin;
// a login shell's may not).
func nftPath() (string, error) {
	if p, err := exec.LookPath("nft"); err == nil {
		return p, nil
	}
	for _, p := range []string{"/usr/sbin/nft", "/sbin/nft", "/usr/local/sbin/nft"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("nft not found (install the nftables package)")
}

// run feeds script to nft -f -.
func run(script string) error {
	if os.Geteuid() != 0 {
		return errors.New("loopback isolation needs root")
	}
	nft, err := nftPath()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nft, "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("nft: %v: %s", err, strings.TrimSpace(out.String()))
	}
	return nil
}

// Apply installs (or replaces) the table for users - this owner's, with
// every other owner's (owners.go).
func Apply(users []User) error {
	if os.Geteuid() != 0 {
		return errors.New("loopback isolation needs root")
	}
	unlock, err := lockOwners()
	if err != nil {
		return err
	}
	defer unlock()
	all, err := mergeOwners(StateDir, owner, users, false)
	if err != nil {
		return err
	}
	script, err := Ruleset(all)
	if err != nil {
		return err
	}
	return run(script)
}

// Remove takes this owner's accounts out of the table, and deletes the
// table when no owner is left (nothing to do if it or nft is missing).
func Remove() error {
	if os.Geteuid() != 0 {
		return nil
	}
	if _, err := nftPath(); err != nil {
		return nil
	}
	unlock, err := lockOwners()
	if err != nil {
		return err
	}
	defer unlock()
	rest, err := mergeOwners(StateDir, owner, nil, true)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		script, err := Ruleset(rest)
		if err != nil {
			return err
		}
		return run(script)
	}
	return run(RemoveScript())
}

// lockOwners serializes the owners' changes of the table.
func lockOwners() (func(), error) {
	if err := os.MkdirAll(StateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(StateDir+"/.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}
