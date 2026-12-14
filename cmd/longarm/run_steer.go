package main

import (
	"fmt"
	"os"
	"slices"

	"longarm/internal/jobs"
	"longarm/internal/steer"
	pb "longarm/proto/longarm/v1"
)

type runSteerOpts struct {
	enabled, changed, oneShot, untilExit bool
	stdinFile                            string
	stdinRedirected                      bool
	settings                             bool
}

func (o runSteerOpts) explicit() bool {
	return o.changed && o.enabled || o.untilExit
}

func (o runSteerOpts) selectAgent(argv []string) (*pb.SteerSpec, error) {
	disabled := o.oneShot || o.changed && !o.enabled
	if disabled && o.explicit() {
		return nil, usagef("--one-shot / --steerable=false contradict --steerable=true / --until-exit")
	}
	if disabled {
		return nil, nil
	}
	prompt, err := steer.Task(argv)
	switch {
	case err != nil:
	case o.stdinFile != "" || o.stdinRedirected:
		err = fmt.Errorf("stdin-driven runs are headless (use --stdin-file - to forward piped stdin)")
	case steer.AgentOf(argv) == steer.Claude && o.settings:
		err = fmt.Errorf("--agent-env settings conflicts with steerable Claude hooks")
	case !prompt && !o.explicit():
		return nil, nil
	}
	if err != nil {
		if o.explicit() {
			return nil, usagef("--steerable: %v", err)
		}
		return nil, nil
	}
	return &pb.SteerSpec{Agent: steer.AgentOf(argv), UntilExit: o.untilExit}, nil
}

func runSteerWorkerReason(st *pb.SteerSpec, info *pb.InfoResponse, auth *pb.AgentAuth, env, secrets map[string]string) string {
	_, envHome := env["COPILOT_HOME"]
	_, secretHome := secrets["COPILOT_HOME"]
	switch {
	case !slices.Contains(info.GetFeatures(), jobs.FeatureSteer):
		return "worker does not support steerable-run; update longarmd"
	case info.GetIsolation() == "per-user":
		return "worker uses per-user isolation"
	case st.Agent == steer.Copilot && (!auth.GetCopilotHome() || envHome || secretHome):
		return "Copilot needs forwarded credentials and a private COPILOT_HOME"
	}
	return ""
}

// Do not read stdin to probe it: the run may be submitted from automation
// with an open pipe. Only --stdin-file opts into forwarding its contents.
func runStdinRedirected() (bool, error) {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false, err
	}
	return info.Mode()&os.ModeNamedPipe != 0 || info.Mode().IsRegular(), nil
}
