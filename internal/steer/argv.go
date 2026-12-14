// Package steer is the logic of steerable runs (docs/steerable-runs.md):
// an agent (Claude Code, Copilot CLI) runs interactively on a job's pseudo
// terminal; its hooks report to the job's shim, which answers its start-up
// screens and ends the run when the agent is done. Pure functions and a
// state machine with an explicit clock; the shim does the I/O.
package steer

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Agents.
const (
	Claude  = "claude"
	Copilot = "copilot"
)

// AgentOf names the agent argv runs ("" = neither).
func AgentOf(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(argv[0], `\`, "/")))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		base = strings.TrimSuffix(base, ext)
	}
	switch base {
	case Claude, Copilot:
		return base
	}
	return ""
}

// Task checks the supported interactive CLI shape without consuming option
// values as prompts. Unknown options stay headless by default: a new agent
// option may request an output protocol or a utility rather than a task.
func Task(argv []string) (bool, error) {
	_, prompt, err := interactiveTask(argv)
	return prompt, err
}

func interactiveTask(argv []string) ([]string, bool, error) {
	agent := AgentOf(argv)
	if agent == "" {
		return nil, false, fmt.Errorf("a steerable run needs a directly invoked claude or copilot")
	}
	out := []string{argv[0]}
	var positional []string
	prompt, printMode := false, false
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			if agent == Claude && i+1 < len(argv) {
				prompt = prompt || strings.TrimSpace(argv[i+1]) != ""
				positional = append(positional, argv[i+1:]...)
				break
			}
			return nil, false, fmt.Errorf("unsupported interactive arguments after --")
		}
		name, _, equals := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "-") {
			if agent == Copilot {
				return nil, false, fmt.Errorf("%s: utility commands are not steerable tasks", a)
			}
			if !prompt && !printMode && strings.Contains("|auth|login|logout|help|config|status|mcp|agent|agents|skills|plugin|plugins|marketplace|install|uninstall|update|upgrade|doctor|setup-token|completion|completions|remote-control|web|desktop|", "|"+a+"|") {
				return nil, false, fmt.Errorf("%s: utility commands are not steerable tasks", a)
			}
			prompt = prompt || strings.TrimSpace(a) != ""
			positional = append(positional, a)
			continue
		}
		if agent == Claude && (a == "-p" || a == "--print") {
			printMode = true
			continue
		}
		if agent == Claude {
			if strings.Contains("|--output-format|--input-format|--include-partial-messages|--replay-user-messages|--json-schema|--max-turns|--max-budget-usd|--fallback-model|", "|"+name+"|") {
				return nil, false, fmt.Errorf("%s requires headless IO; use --one-shot", name)
			}
		}
		if agent == Copilot && strings.HasPrefix(a, "-p") && !strings.HasPrefix(a, "--") && len(a) > 2 {
			prompt = prompt || strings.TrimSpace(a[2:]) != ""
			out = append(out, "-i", a[2:])
			continue
		}
		var values, switches string
		if agent == Claude {
			values = "|--model|--permission-mode|--allowedTools|--allowed-tools|--disallowedTools|--disallowed-tools|--add-dir|--agent|--agents|--system-prompt|--append-system-prompt|--system-prompt-file|--append-system-prompt-file|--mcp-config|--plugin-dir|--resume|--session-id|--setting-sources|"
			switches = "|--dangerously-skip-permissions|--allow-dangerously-skip-permissions|--verbose|--continue|-c|--no-session-persistence|--strict-mcp-config|"
		} else {
			values = "|-p|--prompt|-i|--interactive|--model|--agent|--allow-tool|--deny-tool|--allow-url|--deny-url|--add-dir|--additional-mcp-config|--plugin-dir|--resume|--max-autopilot-continues|"
			switches = "|--allow-all|--allow-all-tools|--allow-all-paths|--allow-all-urls|--continue|--no-ask-user|--disable-builtin-mcps|"
		}
		if strings.Contains(values, "|"+name+"|") {
			start := i
			value := ""
			if equals {
				_, value, _ = strings.Cut(a, "=")
			} else {
				i++
				if i >= len(argv) {
					return nil, false, fmt.Errorf("%s needs a value", name)
				}
				value = argv[i]
			}
			if agent == Copilot && (name == "-p" || name == "--prompt" || name == "-i" || name == "--interactive") {
				prompt = prompt || strings.TrimSpace(value) != ""
				if name == "-p" || name == "--prompt" {
					out = append(out, "-i", value)
					continue
				}
			}
			if name == "--resume" && strings.HasPrefix(value, "-") {
				return nil, false, fmt.Errorf("--resume needs an explicit session id in a steerable run")
			}
			if agent == Claude && strings.Contains("|--allowedTools|--allowed-tools|--disallowedTools|--disallowed-tools|--add-dir|--mcp-config|--plugin-dir|", "|"+name+"|") {
				for i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
					i++
				}
			}
			out = append(out, argv[start:i+1]...)
			continue
		}
		if !equals && strings.Contains(switches, "|"+name+"|") {
			out = append(out, a)
			continue
		}
		return nil, false, fmt.Errorf("%s is not supported in a steerable run; use --one-shot", name)
	}
	if len(positional) > 0 {
		// Keep the prompt out of variadic options, including --add-dir
		// inserted later by agent environment forwarding.
		out = append(out, "--")
		out = append(out, positional...)
	}
	return out, prompt, nil
}

// Interactive turns argv - a print-mode command (claude -p "task", copilot
// -p "task") or an interactive one - into the interactive command of a
// steerable run.
func Interactive(agent string, argv []string) ([]string, error) {
	if AgentOf(argv) != agent || agent == "" {
		return nil, fmt.Errorf("a steerable run runs claude or copilot (the command's first word), not %q", first(argv))
	}
	out, _, err := interactiveTask(argv)
	return out, err
}

// Inject adds the run's hook configuration to the agent's command:
// Claude's --settings file (Copilot's hooks are files in its home).
func Inject(agent string, argv []string, claudeSettings string) []string {
	if agent != Claude || len(argv) == 0 {
		return argv
	}
	out := append([]string{argv[0], "--settings", claudeSettings}, argv[1:]...)
	return out
}

func first(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return argv[0]
}
