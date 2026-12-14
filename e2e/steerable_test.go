package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"longarm/internal/jobs"
)

func TestRunSteerableDefault(t *testing.T) {
	e := newEnv(t)
	e.startLongarmd()
	home := newAgentHome(t)
	claude, copilot := fakeAgents(t)
	withCopilot := append(slices.Clone(home.env), "COPILOT_GITHUB_TOKEN="+e2eCopilotValue)
	for _, tt := range []struct {
		name  string
		flags []string
		argv  []string
		env   []string
		steer bool
	}{
		{"claude prompt", nil, []string{claude, "-p", "task"}, home.env, true},
		{"claude positional", nil, []string{claude, "task"}, home.env, true},
		{"copilot prompt", nil, []string{copilot, "-p", "task"}, withCopilot, true},
		{"explicit true", []string{"--steerable=true"}, []string{claude, "-p", "task"}, home.env, true},
		{"one shot false", []string{"--one-shot=false"}, []string{claude, "-p", "task"}, home.env, true},
		{"explicit false", []string{"--steerable=false"}, []string{claude, "-p", "task"}, home.env, false},
		{"one shot", []string{"--one-shot"}, []string{copilot, "-p", "task"}, withCopilot, false},
		{"structured IO", nil, []string{claude, "-p", "task", "--output-format=json"}, home.env, false},
		{"version", nil, []string{claude, "--version"}, home.env, false},
		{"help", nil, []string{copilot, "--help"}, withCopilot, false},
		{"no prompt", nil, []string{claude, "-p"}, home.env, false},
		{"no private home", []string{"--agent-auth", "none"}, []string{copilot, "-p", "task"}, home.env, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"run", "w1"}, tt.flags...)
			args = append(append(args, "--"), tt.argv...)
			r := longarmWith(t, e.client, tt.env, args...)
			if r.code != 0 {
				t.Fatalf("submit: %+v", r)
			}
			id := strings.TrimSpace(r.stdout)
			spec, err := jobs.Dir(filepath.Join(e.dataDir, "jobs", id)).ReadSpec()
			if err != nil {
				t.Fatal(err)
			}
			if (spec.Steer != nil) != tt.steer || spec.Pty != tt.steer {
				t.Fatalf("steer=%v pty=%v, want %v", spec.Steer, spec.Pty, tt.steer)
			}
			if tt.steer {
				if slices.Contains(spec.Argv, "-p") || !slices.Contains(spec.Argv, "task") {
					t.Fatalf("interactive argv: %q", spec.Argv)
				}
			} else if !slices.Equal(spec.Argv, tt.argv) {
				t.Fatalf("headless argv changed: %q, want %q", spec.Argv, tt.argv)
			}
			// The fake agents exit without reporting a completed turn.
			// Only the submission and mode are under test here.
			e.longarm(e.client, "kill", "w1", id)
		})
	}

	for _, forward := range []bool{false, true} {
		t.Run(map[bool]string{false: "open pipe is not read", true: "stdin payload stays headless"}[forward], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			args := []string{"run", "w1"}
			if forward {
				args = append(args, "--stdin-file", "-")
			}
			cmd := exec.CommandContext(ctx, bins.longarm, append(args, "--", claude, "-p", "task")...)
			cmd.Env = append(append(os.Environ(), "LONGARM_CONFIG_DIR="+e.client), home.env...)
			var stdinBytes int64
			if forward {
				cmd.Stdin = strings.NewReader("input payload")
				stdinBytes = int64(len("input payload"))
			} else {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				defer w.Close()
				cmd.Stdin = r
			}
			var out, errb bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errb
			if err := cmd.Run(); err != nil {
				t.Fatalf("submit: %v: %s", err, errb.String())
			}
			id := strings.TrimSpace(out.String())
			spec, err := jobs.Dir(filepath.Join(e.dataDir, "jobs", id)).ReadSpec()
			if err != nil {
				t.Fatal(err)
			}
			if spec.Steer != nil || spec.Pty || spec.StdinBytes != stdinBytes ||
				!slices.Equal(spec.Argv, []string{claude, "-p", "task"}) {
				t.Fatalf("stdin job: %+v", spec)
			}
			e.longarm(e.client, "kill", "w1", id)
		})
	}
}
