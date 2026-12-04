package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"longarm/internal/hubclient"
	"longarm/internal/longarmd"
	"longarm/internal/nodeid"
	"longarm/internal/pki"
)

// instanceSignIn prepares a sign-in (join, login) of the selected instance:
// its longarmd.toml, and its worker name <host>-NAME unless one is given
// (two instances on one hub need two names).
func instanceSignIn(dataDir string, name *string) error {
	inst := longarmd.Instance()
	if inst == "" {
		return nil
	}
	if err := longarmd.EnsureInstanceConfig(dataDir, inst); err != nil {
		return err
	}
	if *name == "" {
		host, _ := os.Hostname()
		*name = longarmd.InstanceWorkerName(hostNodeName(host), inst)
	}
	return nil
}

// hostNodeName turns a host name into a node name as the hub does for a
// worker that names none (hub sanitizeName): the first label, lower case,
// anything else a dash.
func hostNodeName(host string) string {
	host, _, _ = strings.Cut(strings.ToLower(host), ".")
	var b strings.Builder
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	n := strings.Trim(b.String(), "-_")
	if n == "" {
		n = "worker"
	}
	return nodeid.SafeName(n, "w-")
}

// instanceArg finds --instance in args (before "--"; a value of its own or
// "--instance=NAME"), else env: main settles the instance before it builds
// the commands, whose default dirs and names follow it.
func instanceArg(args []string, env string) (string, error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return env, nil
		case a == "--instance":
			if i+1 >= len(args) {
				return "", fmt.Errorf("--instance needs a name")
			}
			return args[i+1], nil
		case strings.HasPrefix(a, "--instance="):
			return strings.TrimPrefix(a, "--instance="), nil
		}
	}
	return env, nil
}

func instanceCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "instance",
		Short: "Worker instances: more workers on this machine, for other hubs or accounts (ls, add, rm)",
		Long: `Worker instances: one machine runs several workers, each signed in to
another hub - or to another account of the same hub. The worker installers
set up is the primary; an instance has a name, and every longarmd command
takes --instance NAME (env LONGARM_INSTANCE) to work with it:

  longarmd instance add work                        its data dir and longarmd.toml
  longarmd --instance work login work.example.com   sign it in (its own hub, always named)
  longarmd --instance work service install          or: session-mode install (Windows)
  longarmd --instance work status

An instance listens on its own loopback port (7703 on), leaves self-update
and toolchains to the primary (it restarts when the primary updated the
binary) and has its own OS account prefix for per-user isolation.
Instances under one OS account share its files and credentials: fine for
one person's two hubs; use another account or per-user isolation to keep
them apart. docs/multi-hub.md section 6.`,
	}
	var asJSON bool
	ls := &cobra.Command{
		Use: "ls", Short: "List the instances (the registry: " + longarmd.InstancesFile + ")", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			type row struct {
				longarmd.InstanceRecord
				Hub      string `json:"hub,omitempty"`
				Enrolled bool   `json:"enrolled"`
			}
			var rows []row
			for _, r := range longarmd.AllInstances() {
				hc, _ := hubclient.LoadFile(r.DataDir)
				_, err := os.Stat(filepath.Join(r.DataDir, longarmd.TLSDir, pki.NodeCertFile))
				rows = append(rows, row{r, hc.Address, err == nil})
			}
			if asJSON {
				e := json.NewEncoder(os.Stdout)
				e.SetIndent("", "  ")
				if rows == nil {
					rows = []row{}
				}
				return e.Encode(rows)
			}
			if len(rows) == 0 {
				fmt.Println("no instances: only the primary worker (longarmd instance add <name>)")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "INSTANCE\tHUB\tPORT\tRUNS AS\tDATA DIR")
			for _, r := range rows {
				hub, runs := r.Hub, r.RunMode
				switch {
				case hub == "":
					hub = "(not signed in)"
				case !r.Enrolled:
					hub += " (sign-in pending)"
				}
				switch r.RunMode {
				case "service":
					runs = "service " + r.Service
				case "session":
					runs = "session task " + r.Task
				case "":
					runs = "(not installed)"
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", r.Name, hub, r.Port, runs, r.DataDir)
			}
			return tw.Flush()
		},
	}
	ls.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	var dataDir string
	add := &cobra.Command{
		Use: "add <name>", Short: "Add an instance: its data dir and longarmd.toml (then sign it in and install it)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := longarmd.SetInstance(name); err != nil {
				return err
			}
			if name == "" {
				return fmt.Errorf("an instance needs a name")
			}
			dir := dataDir
			if dir == "" {
				dir = longarmd.DefaultDataDir()
			}
			for _, r := range longarmd.AllInstances() {
				if r.Name == name {
					return fmt.Errorf("there is an instance %s already (%s)", name, r.DataDir)
				}
			}
			if err := longarmd.EnsureInstanceConfig(dir, name); err != nil {
				return err
			}
			fmt.Printf("instance %s: %s\nnext:\n  longarmd --instance %s login <hub address>\n  longarmd --instance %s service install   (or session-mode install on Windows)\n",
				name, dir, name, name)
			return nil
		},
	}
	add.Flags().StringVar(&dataDir, "data-dir", "", "its data dir (default: the primary's + -<name>)")
	rm := &cobra.Command{
		Use: "rm <name>", Aliases: []string{"remove"}, Short: "Remove an instance from this machine (sign it out and uninstall it first)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			var rec *longarmd.InstanceRecord
			for _, r := range longarmd.AllInstances() {
				if r.Name == name {
					rec = &r
				}
			}
			if rec == nil {
				return fmt.Errorf("no instance %s (longarmd instance ls)", name)
			}
			for _, f := range []string{filepath.Join(longarmd.TLSDir, pki.NodeCertFile), hubclient.File} {
				if _, err := os.Stat(filepath.Join(rec.DataDir, f)); err == nil {
					return fmt.Errorf("instance %s is signed in (or waits for a sign-in): longarmd --instance %s leave first", name, name)
				}
			}
			if rec.RunMode != "" {
				how := "service uninstall"
				if rec.RunMode == "session" {
					how = "session-mode uninstall"
				}
				return fmt.Errorf("instance %s is installed: longarmd --instance %s %s first", name, name, how)
			}
			if err := os.RemoveAll(rec.DataDir); err != nil {
				return err
			}
			if err := longarmd.RemoveInstance(longarmd.InstanceRegistryPath(), name); err != nil {
				return err
			}
			fmt.Printf("removed instance %s\n", name)
			return nil
		},
	}
	units := &cobra.Command{
		Use: "units", Hidden: true, Args: cobra.NoArgs,
		Short: "Plumbing for the package scripts: name, service, data dir, user of every instance installed as a service (tab-separated)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, r := range longarmd.AllInstances() {
				if r.RunMode == "service" && r.Service != "" {
					fmt.Printf("%s\t%s\t%s\t%s\n", r.Name, r.Service, r.DataDir, r.User)
				}
			}
			return nil
		},
	}
	c.AddCommand(ls, add, rm, units)
	return c
}
