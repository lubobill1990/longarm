package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"longarm/internal/desktopsvc"
	"longarm/internal/platform"
	"longarm/internal/screen"
	pb "longarm/proto/longarm/v1"
)

// desktopServiceCmd: the Longarm Desktop service (internal/desktopsvc).
func desktopServiceCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "desktop-service",
		Short: "The Longarm Desktop service (Windows) / desktop agent (macOS): remote desktop for service workers",
		Long: `The Longarm Desktop service lets the owner of this worker see and use the
screen someone at the machine sees - UAC prompts, the lock screen and
Ctrl+Alt+Del included - with longarm desktop. A LocalSystem service (the
MSI installs it with the worker role) keeps an agent running as SYSTEM in
the console session; longarmd relays its owner's stream there. Only
SYSTEM, administrators and the accounts given at install (the worker's)
may use the agent.

macOS: longarmd (a LaunchDaemon) can't see the screen; install puts a
LaunchAgent in /Library/LaunchAgents that runs the agent as the signed-in
user in each login session, and longarmd relays to the agent of its own
user. Allow longarmd in System Settings > Privacy & Security > Screen
Recording and Accessibility (the agent asks when it starts).
docs/remote-desktop.md.`,
	}
	var clients []string
	install := &cobra.Command{
		Use:   "install",
		Short: "Install (or update) and start the service (elevated)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if runtime.GOOS == "darwin" {
				return installMacAgent()
			}
			if !platform.Elevated() {
				return errors.New("run it elevated (as administrator): the service runs as SYSTEM")
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if len(clients) == 0 {
				// The worker's accounts: this user, and longarmd's service account.
				if sid := desktopsvc.CurrentUserSID(); sid != "" {
					clients = append(clients, sid)
				}
			}
			var sids []string
			for _, c := range clients {
				if strings.HasPrefix(c, "S-1-") {
					sids = append(sids, c)
					continue
				}
				sid, err := desktopsvc.AccountSID(c)
				if err != nil {
					return fmt.Errorf("--client %s: %w", c, err)
				}
				sids = append(sids, sid)
			}
			if err := desktopsvc.Install(exe, sids); err != nil {
				return err
			}
			fmt.Printf("the %s service runs; its agent is for SYSTEM, administrators and %v\n", desktopsvc.ServiceName, sids)
			return nil
		},
	}
	install.Flags().StringSliceVar(&clients, "client", nil, "an account (or SID) that may use the agent: longarmd's (default: you)")
	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the service (elevated)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !platform.Elevated() {
				return errors.New("run it elevated (as administrator)")
			}
			return desktopsvc.Uninstall()
		},
	}
	status := &cobra.Command{
		Use:   "status",
		Short: "Whether the service is installed and its agent answers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !desktopsvc.Installed() {
				fmt.Println("not installed")
				return nil
			}
			ag, ok := desktopsvc.Agent(cmd.Context())
			fmt.Printf("installed; agent: %v; clients: %v\n", map[bool]string{true: "answers", false: "not reachable from this account"}[ok], desktopsvc.Clients())
			if ok {
				// What the agent itself can do (macOS: the permissions).
				ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
				defer cancel()
				r, err := ag.Displays(ctx, &pb.DesktopDisplaysRequest{})
				switch {
				case err != nil:
					fmt.Println("agent:", err)
				case r.NativeReason != "":
					fmt.Println("agent: no remote desktop:", r.NativeReason)
				default:
					fmt.Printf("agent: ready, %d display(s)\n", len(r.Displays))
				}
			}
			return nil
		},
	}
	run := &cobra.Command{
		Use:    "run",
		Short:  "Run the service (the service manager does)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !desktopsvc.RunningAsSystem() {
				return errors.New("the Longarm Desktop service runs as LocalSystem")
			}
			log, done := desktopLog("service.log")
			defer done()
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			fn := func(ctx context.Context) error { return desktopsvc.RunService(ctx, exe, log) }
			if handled, err := platform.RunAsService(desktopsvc.ServiceName, fn); handled {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return fn(ctx)
		},
	}
	c.AddCommand(install, uninstall, status, run)
	return c
}

// installMacAgent is desktop-service install on macOS: the LaunchAgent.
func installMacAgent() error {
	if !platform.Elevated() {
		return errors.New("run it with sudo: the LaunchAgent goes to /Library/LaunchAgents, for every login session")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := desktopsvc.Install(exe, nil); err != nil {
		return err
	}
	fmt.Println("the desktop agent runs in each login session (" + desktopsvc.AgentPlist + ");\n" +
		"allow longarmd in System Settings > Privacy & Security > Screen Recording and Accessibility")
	return nil
}

// desktopAgentCmd: the agent the service (Windows) or launchd (macOS)
// starts in the user's session.
func desktopAgentCmd() *cobra.Command {
	var checkAccess bool
	c := &cobra.Command{
		Use:    "desktop-agent",
		Short:  "The remote desktop's agent in the user's session (Windows: SYSTEM; macOS: the signed-in user)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if checkAccess {
				// What a new process may do (macOS decides it per process).
				scr, in := screen.AccessGranted()
				fmt.Printf("screen=%v input=%v\n", scr, in)
				return nil
			}
			if runtime.GOOS != "darwin" && !desktopsvc.RunningAsSystem() {
				return errors.New("the desktop agent runs as SYSTEM (the Longarm Desktop service starts it)")
			}
			log, done := desktopLog("agent.log")
			defer done()
			return desktopsvc.RunAgent(cmd.Context(), log)
		},
	}
	c.Flags().BoolVar(&checkAccess, "check-access", false, "print the macOS permissions this process has, without asking, and exit")
	return c
}

func desktopLog(name string) (*slog.Logger, func()) {
	f, err := desktopsvc.LogFile(name)
	if err != nil {
		return slog.Default(), func() {}
	}
	return slog.New(slog.NewTextHandler(f, nil)), func() { f.Close() }
}
