package main

import (
	"slices"
	"strings"
	"testing"

	"longarm/internal/jobs"
	"longarm/internal/steer"
	pb "longarm/proto/longarm/v1"
)

func TestRunSteerSelection(t *testing.T) {
	for _, tt := range []struct {
		name string
		argv []string
		opts runSteerOpts
		want bool
		fail bool
	}{
		{"claude print", []string{"claude", "-p", "task"}, runSteerOpts{}, true, false},
		{"copilot print", []string{"copilot", "-p", "task", "--allow-all"}, runSteerOpts{}, true, false},
		{"claude positional", []string{"claude", "task"}, runSteerOpts{}, true, false},
		{"copilot interactive", []string{"copilot", "-i", "task"}, runSteerOpts{}, true, false},
		{"explicit false", []string{"claude", "-p", "task"}, runSteerOpts{changed: true}, false, false},
		{"one shot", []string{"claude", "-p", "task"}, runSteerOpts{oneShot: true}, false, false},
		{"both opt outs", []string{"claude"}, runSteerOpts{oneShot: true, changed: true}, false, false},
		{"contradict true", []string{"claude"}, runSteerOpts{enabled: true, changed: true, oneShot: true}, false, true},
		{"contradict until false", []string{"claude"}, runSteerOpts{changed: true, untilExit: true}, false, true},
		{"contradict until one shot", []string{"claude"}, runSteerOpts{untilExit: true, oneShot: true}, false, true},
		{"until implies steer", []string{"claude", "-p", "task"}, runSteerOpts{untilExit: true}, true, false},
		{"explicit empty agent", []string{"claude"}, runSteerOpts{enabled: true, changed: true}, true, false},
		{"no prompt", []string{"claude", "-p"}, runSteerOpts{}, false, false},
		{"model not prompt", []string{"claude", "--model", "example-model"}, runSteerOpts{}, false, false},
		{"system prompt not task", []string{"claude", "--system-prompt", "task"}, runSteerOpts{}, false, false},
		{"tool list not task", []string{"claude", "--allowedTools", "Read", "Bash"}, runSteerOpts{}, false, false},
		{"directory list not task", []string{"claude", "--add-dir", "dir1", "dir2"}, runSteerOpts{}, false, false},
		{"utility word as task", []string{"claude", "-p", "update"}, runSteerOpts{}, true, false},
		{"prompt contains option", []string{"copilot", "-p", "--version"}, runSteerOpts{}, true, false},
		{"options after separator are text", []string{"claude", "--", "--output-format=json"}, runSteerOpts{}, true, false},
		{"stdin file", []string{"claude", "-p", "task"}, runSteerOpts{stdinFile: "-"}, false, false},
		{"piped stdin", []string{"claude", "-p", "task"}, runSteerOpts{stdinRedirected: true}, false, false},
		{"settings env", []string{"claude", "-p", "task"}, runSteerOpts{settings: true}, false, false},
		{"copilot settings env", []string{"copilot", "-p", "task"}, runSteerOpts{settings: true}, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := slices.Clone(tt.argv)
			st, err := tt.opts.selectAgent(tt.argv)
			if (err != nil) != tt.fail || (st != nil) != tt.want || !slices.Equal(before, tt.argv) {
				t.Fatalf("selection: %v, %v; argv %q", st, err, tt.argv)
			}
			if st != nil && st.UntilExit != tt.opts.untilExit {
				t.Fatal("lost --until-exit")
			}
		})
	}
}

func TestRunSteerIncompatibilities(t *testing.T) {
	for _, argv := range [][]string{
		{"git", "--version"}, {"pwsh", "-c", "claude -p task"}, {"sh", "-c", "copilot -p task"},
		{"claude", "--version"}, {"claude", "-p", "task", "--help"}, {"copilot", "--help"},
		{"claude", "mcp", "list"}, {"copilot", "login"}, {"claude", "doctor"}, {"copilot", "help"},
		{"claude", "-p", "task", "--settings=x.json"},
		{"claude", "-p", "task", "--output-format", "json"},
		{"claude", "-p", "task", "--input-format=stream-json"},
		{"claude", "-p", "task", "--json-schema", "{}"},
		{"copilot", "-p", "task", "--output-format=json"},
		{"copilot", "-p", "task", "--no-interactive"},
		{"copilot", "-p", "task", "-s"}, {"claude", "-p", "task", "--future-option"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			st, err := (runSteerOpts{}).selectAgent(argv)
			if st != nil || err != nil {
				t.Fatalf("default must preserve headless argv: %v, %v", st, err)
			}
			if _, err := (runSteerOpts{enabled: true, changed: true}).selectAgent(argv); err == nil {
				t.Fatal("explicit true must reject incompatibility")
			}
			if _, err := (runSteerOpts{oneShot: true}).selectAgent(argv); err != nil {
				t.Fatalf("one-shot must pass through: %v", err)
			}
		})
	}
	for _, o := range []runSteerOpts{
		{stdinFile: "-"}, {stdinRedirected: true}, {settings: true},
	} {
		o.changed, o.enabled = true, true
		if _, err := o.selectAgent([]string{"claude", "-p", "task"}); err == nil {
			t.Fatalf("explicit true must reject %+v", o)
		}
	}
}

func TestRunSteerWorkerCompatibility(t *testing.T) {
	info := &pb.InfoResponse{Features: []string{jobs.FeatureSteer}}
	for _, tt := range []struct {
		agent string
		info  *pb.InfoResponse
		auth  *pb.AgentAuth
		env   map[string]string
		want  string
	}{
		{steer.Claude, info, nil, nil, ""},
		{steer.Claude, &pb.InfoResponse{}, nil, nil, "does not support"},
		{steer.Claude, &pb.InfoResponse{Features: info.Features, Isolation: "per-user"}, nil, nil, "per-user"},
		{steer.Copilot, info, nil, nil, "private COPILOT_HOME"},
		{steer.Copilot, info, &pb.AgentAuth{CopilotHome: true}, nil, ""},
		{steer.Copilot, info, &pb.AgentAuth{CopilotHome: true}, map[string]string{"COPILOT_HOME": ""}, "private COPILOT_HOME"},
	} {
		for _, secret := range []bool{false, true} {
			env, secrets := tt.env, map[string]string(nil)
			if secret {
				env, secrets = nil, tt.env
			}
			got := runSteerWorkerReason(&pb.SteerSpec{Agent: tt.agent}, tt.info, tt.auth, env, secrets)
			if tt.want == "" && got != "" || tt.want != "" && !strings.Contains(got, tt.want) {
				t.Errorf("%+v: %q, want %q", tt, got, tt.want)
			}
		}
	}
}

func TestRunSteerFlagParsing(t *testing.T) {
	for _, args := range [][]string{
		{"--one-shot", "--steerable=true"},
		{"--steerable=true", "--one-shot"},
		{"--steerable=false", "--until-exit"},
		{"--until-exit", "--one-shot"},
	} {
		c := runCmd()
		c.SetArgs(append(args, "--", "claude", "-p", "task"))
		if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "contradict") {
			t.Fatalf("%q: %v", args, err)
		}
	}
}
