package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"longarm/internal/client"
)

// Which hub a command uses and what its arguments become.
func TestSelectHub(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LONGARM_CONFIG_DIR", base)
	t.Setenv(client.HubEnv, "")
	for _, n := range []string{"work", "home"} {
		if _, err := client.AddHub(base, n); err != nil {
			t.Fatal(err)
		}
	}
	work, home := client.HubDir(base, "work"), client.HubDir(base, "home")
	for _, c := range []struct {
		name    string
		current string // longarm hub use
		env     string
		args    []string
		dir     string   // configDir the command sees
		got     []string // its arguments
		on      string   // its --on
		src     string   // cp's source hub (sourceHub)
		err     string
	}{
		{name: "default", args: []string{"exec", "w1", "--", "hostname"}, dir: base, got: []string{"w1", "hostname"}},
		{name: "current hub", current: "work", args: []string{"exec", "w1", "--", "hostname"}, dir: work, got: []string{"w1", "hostname"}},
		{name: "--hub", current: "work", args: []string{"--hub", "home", "exec", "w1", "--", "hostname"}, dir: home, got: []string{"w1", "hostname"}},
		{name: "env", env: "home", args: []string{"exec", "w1", "--", "hostname"}, dir: home, got: []string{"w1", "hostname"}},
		{name: "target", current: "work", args: []string{"exec", "w1@home", "--", "hostname"}, dir: home, got: []string{"w1", "hostname"}},
		{name: "default target", current: "work", args: []string{"exec", "w1@default", "--", "hostname"}, dir: base, got: []string{"w1", "hostname"}},
		// a command given to the worker is never rewritten
		{name: "command untouched", args: []string{"exec", "w1", "echo", "me@home"}, dir: base, got: []string{"w1", "echo", "me@home"}},
		{name: "after dash", args: []string{"exec", "--", "echo", "me@home"}, dir: base, got: []string{"echo", "me@home"}},
		{name: "file spec", args: []string{"get", "w1@home:src/a.txt", "a.txt"}, dir: home, got: []string{"w1:src/a.txt", "a.txt"}},
		{name: "local file with @", args: []string{"put", "a@home", "w1:/tmp"}, dir: base, got: []string{"a@home", "w1:/tmp"}},
		{name: "ad hoc", args: []string{"get", "w1@127.0.0.1:7701:/x", "x"}, dir: base, got: []string{"w1@127.0.0.1:7701:/x", "x"}},
		{name: "cp one hub", args: []string{"cp", "w1@home:a", "w2@home:b"}, dir: home, got: []string{"w1:a", "w2:b"}},
		{name: "flag", args: []string{"exec", "--on", "w1@work", "--", "hostname"}, dir: work, got: []string{"hostname"}, on: "w1"},
		{name: "unknown hub stays a name", args: []string{"exec", "w1@nope", "--", "hostname"}, dir: base, got: []string{"w1@nope", "hostname"}},
		// cp between two hubs: on the target's, through this machine
		{name: "cp two hubs", args: []string{"cp", "w1@home:a", "w2@work:b"}, dir: work, got: []string{"w1:a", "w2:b"}, src: "home"},
		{name: "cp two hubs and --hub", args: []string{"--hub", "work", "cp", "w1@home:a", "w2@work:b"}, err: "different hubs"},
		{name: "two hubs", args: []string{"speedtest", "w1@home", "w2@work"}, err: "different hubs"},
		// handoff between two hubs: --from is the source, whichever comes first
		{name: "handoff two hubs", args: []string{"handoff", "--to", "w1@work", "--from", "w1@home", "--latest"}, dir: work, got: []string{}, src: "home"},
		{name: "handoff one hub", args: []string{"handoff", "--to", "w2@home", "--from", "w1@home", "--latest"}, dir: home, got: []string{}},
		{name: "--hub against target", args: []string{"--hub", "work", "exec", "w1@home", "--", "x"}, err: "but --hub says work"},
		{name: "unknown --hub", args: []string{"--hub", "nope", "exec", "w1", "--", "x"}, err: "no hub named nope"},
		{name: "--config-dir and --hub", args: []string{"--config-dir", base, "--hub", "work", "exec", "w1", "--", "x"}, err: "give one"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := client.SetCurrentHub(base, orDefault(c.current, client.DefaultHubName)); err != nil {
				t.Fatal(err)
			}
			t.Setenv(client.HubEnv, c.env)
			baseConfigDir, hubName = "", ""
			root := newRootCmd()
			root.PersistentPreRunE = selectHub
			var dir, on string
			var got []string
			capture := func(cmd *cobra.Command, args []string) error {
				dir, got = configDir, slices.Clone(args)
				if f := cmd.Flags().Lookup("on"); f != nil {
					on = f.Value.String()
				}
				return nil
			}
			for _, p := range []string{"exec", "get", "put", "cp", "handoff"} {
				sub, _, _ := root.Find([]string{p})
				sub.RunE = capture
			}
			root.SetArgs(c.args)
			err := root.Execute()
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Clean(dir) != filepath.Clean(c.dir) || !slices.Equal(got, c.got) || on != c.on || sourceHub != c.src {
				t.Fatalf("dir %s args %q --on %q source hub %q; want %s %q %q %q", dir, got, on, sourceHub, c.dir, c.got, c.on, c.src)
			}
		})
	}
}

func writeHubCache(t *testing.T, dir, name string) {
	t.Helper()
	b := []byte(`{"nodes":[{"name":"` + name + `","state":"approved"}]}`)
	if err := os.WriteFile(filepath.Join(dir, hubCacheFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func orDefault(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// login --hub creates a hub; other commands refuse an unknown one.
func TestSelectHubCreates(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LONGARM_CONFIG_DIR", base)
	t.Setenv(client.HubEnv, "")
	baseConfigDir, hubName = "", ""
	root := newRootCmd()
	root.PersistentPreRunE = selectHub
	login, _, _ := root.Find([]string{"login"})
	var dir string
	login.RunE = func(*cobra.Command, []string) error { dir = configDir; return nil }
	root.SetArgs([]string{"--hub", "work", "login", "hub.example.com"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if dir != client.HubDir(base, "work") || !client.HubExists(base, "work") {
		t.Fatalf("login --hub work: dir %s", dir)
	}
}

// An unknown worker another hub knows (its cache) says so.
func TestOtherHubsHint(t *testing.T) {
	base := t.TempDir()
	client.AddHub(base, "work")
	writeHubCache(t, client.HubDir(base, "work"), "w9")
	baseConfigDir, hubName = base, client.DefaultHubName
	defer func() { baseConfigDir, hubName = "", "" }()
	err := unknownWorkerError("w9", base, nil)
	if !strings.Contains(err.Error(), "w9@work") {
		t.Fatalf("err = %v", err)
	}
	if err := unknownWorkerError("w8", base, nil); strings.Contains(err.Error(), "@") {
		t.Fatalf("err = %v", err)
	}
	var ue *client.UnknownHubError
	if errors.As(client.SetCurrentHub(base, "nope"), &ue) && !strings.Contains(ue.Error(), "default, work") {
		t.Fatalf("UnknownHubError = %v", ue)
	}
}
