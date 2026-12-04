package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"longarm/internal/client"
	pb "longarm/proto/longarm/v1"
)

// Several hubs (docs/multi-hub.md): a hub is a config dir of its own
// (client.HubDir). Which one a command uses, first match wins:
//
//   - --config-dir given: that dir (no hub may be named besides);
//   - --hub NAME or LONGARM_HUB=NAME;
//   - a target "<worker>@<hub>" (hubTargets): its hub, every such target
//     naming the same one;
//   - the current hub (longarm hub use), else default.
//
// A "@<hub>" suffix is removed from the arguments before the command
// runs, so the rest of the CLI only ever sees plain targets of one hub.

// hubFlag is --hub; hubName the hub this run uses; baseConfigDir the
// default hub's config dir (the one the others live below).
var hubFlag, hubName, baseConfigDir string

// hubCreating: commands that sign in to a hub may name a new one with
// --hub (its config dir is created).
var hubCreating = map[string]bool{"login": true, "join": true}

// selectHub settles configDir for the command (root PersistentPreRunE).
func selectHub(cmd *cobra.Command, args []string) error {
	cd := cmd.Flags().Lookup("config-dir")
	explicitDir := cd != nil && cd.Changed
	if baseConfigDir == "" {
		baseConfigDir = client.DefaultConfigDir()
	}
	named, from := hubFlag, "--hub"
	if named == "" {
		named, from = os.Getenv(client.HubEnv), client.HubEnv
	}
	if explicitDir {
		if hubFlag != "" {
			return usagef("--config-dir and --hub name the client's config both: give one")
		}
		hubName = ""
		return nil
	}
	ats, err := hubTargets(cmd, args)
	if err != nil {
		return err
	}
	at := ""
	sourceHub = ""
	if len(ats) == 2 && ats[0].hub != ats[1].hub && twoHubCmds[cliCommandName(cmd)] && named == "" && ats[0].src != ats[1].src {
		// cp / handoff from one hub's worker to another's, through this
		// machine (cphubs.go, handoff.go): the command runs on the target's
		// hub, the source's is sourceHub
		src, dst := ats[0], ats[1]
		if dst.src {
			src, dst = dst, src
		}
		sourceHub, at = src.hub, dst.hub
		ats = []hubTarget{dst, src}
	}
	for _, a := range ats {
		switch {
		case at == "" || sourceHub != "":
			at = cmp.Or(at, a.hub)
		case a.hub != at:
			return usagef("%s and %s are on different hubs (%s, %s): one command works with one hub", ats[0].arg, a.arg, at, a.hub)
		}
	}
	name := named
	switch {
	case named != "" && at != "" && named != at:
		return usagef("%s is on hub %s, but %s says %s", ats[0].arg, at, from, named)
	case named == "" && at != "":
		name = at
	case named == "":
		name = client.CurrentHub(baseConfigDir)
	}
	if !client.ValidHubName(name) {
		return usagef("%s %q: not a hub name (lower-case letters, digits and dashes)", from, name)
	}
	if !client.HubExists(baseConfigDir, name) {
		if !hubCreating[cliCommandName(cmd)] {
			return usageErr(&client.UnknownHubError{Name: name, Known: client.HubNames(baseConfigDir)})
		}
		if _, err := client.AddHub(baseConfigDir, name); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "longarm: new hub %s (%s)\n", name, client.HubDir(baseConfigDir, name))
	}
	for _, a := range ats {
		a.set(a.target)
	}
	hubName, configDir = name, client.HubDir(baseConfigDir, name)
	return nil
}

// hubTarget is one "<worker>@<hub>" found in the arguments or flags.
type hubTarget struct {
	arg, target, hub string
	set              func(string) // replaces the argument by target
	src              bool         // the source of a cp / handoff (its first argument, --from)
}

// sourceHub: a cp or handoff between two hubs - the source's hub (the
// command runs on the target's); "" = one hub.
var sourceHub string

// twoHubCmds may name two hubs: a source and a target (through this machine).
var twoHubCmds = map[string]bool{"cp": true, "handoff": true}

// fileSpecCmds take "<worker>:<path>" arguments; listCmds a list of workers.
var (
	fileSpecCmds = map[string]bool{"put": true, "get": true, "sync": true, "cp": true, "link create": true}
	listCmds     = map[string]bool{"ls": true, "ssh-config": true, "speedtest": true}
	targetFlags  = []string{"on", "to", "from", "worker"}
)

// hubTargets finds the arguments that name a worker of another hub: the
// positions a worker (or a job) is named at - the first argument (not a
// command after "--"), every argument of ls / ssh-config / speedtest,
// every "<worker>@<hub>:<path>" of put / get / sync / cp / link create -
// and the flags --on, --to, --from, --worker. A command given to a worker
// is never looked at.
func hubTargets(cmd *cobra.Command, args []string) ([]hubTarget, error) {
	name := cliCommandName(cmd)
	dash := cmd.ArgsLenAtDash()
	if dash < 0 {
		dash = len(args)
	}
	var out []hubTarget
	try := func(i int, file bool) {
		a := args[i]
		spec, rest := a, ""
		if file {
			at := strings.LastIndexByte(a, '@')
			c := strings.IndexByte(a[max(at, 0):], ':')
			if at <= 0 || c < 0 {
				return
			}
			spec, rest = a[:at+c], a[at+c:]
		}
		t, h, ok := client.SplitHubTarget(baseConfigDir, spec)
		if ok {
			out = append(out, hubTarget{arg: a, target: t + rest, hub: h, set: func(v string) { args[i] = v }, src: i == 0})
		}
	}
	switch {
	case fileSpecCmds[name]:
		for i := 0; i < dash; i++ {
			try(i, true)
		}
	case listCmds[name]:
		for i := 0; i < dash; i++ {
			try(i, false)
		}
	case dash > 0:
		// exec / run: without "--" the arguments after the worker are its command
		try(0, false)
	}
	for _, fn := range targetFlags {
		f := cmd.Flags().Lookup(fn)
		if f == nil || !f.Changed || f.Value.Type() != "string" {
			continue
		}
		t, h, ok := client.SplitHubTarget(baseConfigDir, f.Value.String())
		if ok {
			ff := f
			out = append(out, hubTarget{arg: "--" + fn + " " + f.Value.String(), target: t, hub: h,
				set: func(v string) { _ = ff.Value.Set(v) }, src: fn == "from"})
		}
	}
	return out, nil
}

// sshHubAlias is a worker's Host alias in ssh_config (longarm ssh-config):
// its name, with ".<hub>" on any hub but the default - two hubs may both
// have a w1 (their known_hosts are each hub's own already).
func sshHubAlias(name string) string {
	if hubName == "" || hubName == client.DefaultHubName {
		return name
	}
	return name + "." + hubName
}

// otherHubsWith names the other hubs whose cached worker list (no
// network) has a worker named name, for "no worker named X" errors.
func otherHubsWith(name string) []string {
	if baseConfigDir == "" || hubName == "" {
		return nil
	}
	var out []string
	for _, h := range client.ListHubs(baseConfigDir) {
		if h.Name == hubName {
			continue
		}
		for _, n := range cachedNodesIn(h.Dir) {
			if n.Name == name && n.State != "revoked" && n.State != "pending" {
				out = append(out, h.Name)
				break
			}
		}
	}
	return out
}

// otherHubsHint is the note on an unknown worker that another hub knows.
func otherHubsHint(name string) string {
	hs := otherHubsWith(name)
	if len(hs) == 0 {
		return ""
	}
	q := make([]string, len(hs))
	for i, h := range hs {
		q[i] = name + "@" + h
	}
	return fmt.Sprintf("; hub %s has one: %s", strings.Join(hs, ", "), strings.Join(q, " or "))
}

// lsAllHubs is longarm ls --all-hubs: longarm --hub <name> ls for every
// hub signed in to, at once, printed one after the other (JSON: by hub).
func lsAllHubs(cmd *cobra.Command, args []string, asJSON bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	pass := []string{}
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if f.Name != "all-hubs" && f.Name != "hub" && f.Name != "config-dir" {
			pass = append(pass, "--"+f.Name+"="+f.Value.String())
		}
	})
	type answer struct {
		out, errOut bytes.Buffer
		err         error
	}
	var hubs []client.HubProfile
	for _, h := range client.ListHubs(baseConfigDir) {
		if h.Address != "" {
			hubs = append(hubs, h)
		}
	}
	if len(hubs) == 0 {
		return notFoundf("this machine is signed in to no hub: longarm login")
	}
	answers := make([]*answer, len(hubs))
	var wg sync.WaitGroup
	for i, h := range hubs {
		a := &answer{}
		answers[i] = a
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := exec.CommandContext(cmd.Context(), exe, append(append([]string{"--hub", h.Name, "ls"}, pass...), args...)...)
			c.Env = append(os.Environ(), client.HubEnv+"=")
			c.Stdout, c.Stderr = &a.out, &a.errOut
			a.err = c.Run()
		}()
	}
	wg.Wait()
	failed := 0
	if asJSON {
		all := map[string]json.RawMessage{}
		for i, h := range hubs {
			a := answers[i]
			os.Stderr.Write(a.errOut.Bytes())
			if a.err != nil || !json.Valid(a.out.Bytes()) {
				failed++
				continue
			}
			all[h.Name] = json.RawMessage(bytes.TrimSpace(a.out.Bytes()))
		}
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		if err := e.Encode(all); err != nil {
			return err
		}
	} else {
		for i, h := range hubs {
			a := answers[i]
			if i > 0 {
				fmt.Println()
			}
			fmt.Printf("hub %s (%s): name its workers <worker>@%s\n", h.Name, h.Address, h.Name)
			os.Stdout.Write(a.out.Bytes())
			os.Stderr.Write(a.errOut.Bytes())
			if a.err != nil {
				failed++
			}
		}
	}
	if failed == len(hubs) {
		return &exitError{code: exitLongarmError}
	}
	return nil
}

// ---------------------------------------------------------------- longarm hub

func hubCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "hub",
		Short: "The hubs this machine is signed in to: list, add, switch (longarm hub use), remove",
		Long: `The hubs this machine is signed in to. Every hub has a config dir of its
own - certificate, hub cache, longarm daemon - and they stay connected side
by side; a command works with one of them: --hub NAME (env LONGARM_HUB), a
target written <worker>@<hub>, else the current hub (longarm hub use).
The config dir a machine signed in to first is the hub named "default".

  longarm hub add work                   a new, empty hub
  longarm --hub work login work.example.com
  longarm hub use work                   the current hub from now on
  longarm exec w1@default -- hostname    one command on another hub's worker`,
	}
	var asJSON bool
	ls := &cobra.Command{
		Use: "ls", Short: "List the hubs (* = current)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			hs := client.ListHubs(baseConfigDir)
			if asJSON {
				type row struct {
					Name    string `json:"name"`
					Address string `json:"address,omitempty"`
					Dir     string `json:"dir"`
					Current bool   `json:"current"`
				}
				rows := make([]row, len(hs))
				for i, h := range hs {
					rows[i] = row{h.Name, h.Address, h.Dir, h.Current}
				}
				e := json.NewEncoder(os.Stdout)
				e.SetIndent("", "  ")
				return e.Encode(rows)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "  HUB\tADDRESS\tCONFIG DIR")
			for _, h := range hs {
				mark, addr := " ", h.Address
				if h.Current {
					mark = "*"
				}
				if addr == "" {
					addr = "(not signed in)"
				}
				fmt.Fprintf(tw, "%s %s\t%s\t%s\n", mark, h.Name, addr, h.Dir)
			}
			return tw.Flush()
		},
	}
	ls.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	add := &cobra.Command{
		Use: "add <name>", Short: "Add a hub (then: longarm --hub <name> login <hub address>)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := client.AddHub(baseConfigDir, args[0])
			if err != nil {
				return usageErr(err)
			}
			fmt.Printf("hub %s: %s\nsign in: longarm --hub %s login <hub address>\n", args[0], dir, args[0])
			return nil
		},
	}
	use := &cobra.Command{
		Use: "use <name>", Short: "Make a hub the current one (commands without --hub or <worker>@<hub> use it)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := client.SetCurrentHub(baseConfigDir, args[0]); err != nil {
				return usageErr(err)
			}
			fmt.Printf("current hub: %s\n", args[0])
			return nil
		},
	}
	rm := &cobra.Command{
		Use: "rm <name>", Aliases: []string{"remove"}, Short: "Remove a hub's config dir (sign out there first: longarm --hub <name> leave)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if name == client.DefaultHubName {
				return usagef("the default hub is the config dir itself: sign it out with longarm --hub default leave")
			}
			if !client.ValidHubName(name) || !client.HubExists(baseConfigDir, name) {
				return usageErr(&client.UnknownHubError{Name: name, Known: client.HubNames(baseConfigDir)})
			}
			dir := client.HubDir(baseConfigDir, name)
			for _, f := range []string{client.TLSDir, "hub.toml"} {
				if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
					return usagef("this machine is still signed in to hub %s: longarm --hub %s leave first (it revokes the sign-in there)", name, name)
				}
			}
			// its longarm daemon (if it runs) goes first
			configDir = dir
			if dc, closeFn, err := daemonClient(false); err == nil {
				_, _ = dc.Shutdown(cmd.Context(), &pb.ShutdownRequest{})
				closeFn()
			}
			// the daemon's files (its log) are open until it is gone
			var err error
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
				if err = os.RemoveAll(dir); err == nil || time.Now().After(deadline) {
					break
				}
			}
			if err != nil {
				return err
			}
			if client.CurrentHub(baseConfigDir) == client.DefaultHubName {
				_ = client.SetCurrentHub(baseConfigDir, client.DefaultHubName)
			}
			fmt.Printf("removed hub %s\n", name)
			return nil
		},
	}
	c.AddCommand(ls, add, use, rm)
	return c
}
