# Sessions window (docs/agent-sessions-ui.md)

## Focusing an open Sessions window on macOS and Linux

`POST /trayapi/sessions/open` on an open window sets `location.hash`
through Wails' `ExecJS` (`cmd/longarm-tray/shell_wails.go`). It is
verified on Windows only, where Wails injects its runtime into every page;
if the hash doesn't change on macOS / Linux, switch to
`SetURL(srv.SessionsURL(hash, false))` (only the hash changes, the page
doesn't reload).

## Remember the Sessions window's size and position

The window always opens at 1200×760. The popup already remembers its
position (`tray-window.json` in the client config dir: `windowPrefsFile`,
`internal/tray/roles.go`); store the Sessions window's bounds the same way
and restore them in `shell_wails.go`.

## A test for the Sessions window's options

`shell_wails_test.go` has `TestPopupIsAnApp` for the popup; add the same
for `sessionsOptions` (normal frame, not always-on-top, not hidden on
focus loss, resizable).

## Agents in jobs on per-user isolation workers

The list finds a job's (or session's) private Copilot home under the
worker's data dir (`Node.Info` data_dir, `cmd/longarm/daemon_agents_jobs.go`).
With per-user isolation the worker leaves data_dir out for non-admin
callers and the homes live in the user's space
(`<data>/users/la-<user>/agent-home`), so Copilot conversations of jobs
aren't listed there; Claude Code ones are, but not as the job's. Needs the
user's space root from the worker (an `InfoResponse` field, or a path the
caller may resolve).

## `longarm ui open sessions --job` for a job without an agent session

The Sessions window selects the job named in its hash (`job=`,
`findTarget` in `web/src/sessions/SessionsApp.tsx`) only when the list has
it: steerable runs and agent jobs. A plain job (`longarm run -- pnpm
test`) never shows up, so the window opens without a selection and says
nothing. Either say "job X has no session; see My jobs" when the list has
loaded without it, or have `ui open sessions --job` fall back to the `jobs`
page (it would need to know the job's kind: `longarm jobs --id`).

## Unicode 11 widths in the terminals

Claude Code and other TUIs draw emoji, CJK and their own symbols at
Unicode 11 widths; xterm.js defaults to Unicode 6, so a line with such a
character can come out shifted. `@xterm/addon-unicode11@0.9.0` (the one
for xterm 6) fixes it - plumb loads it - but adding the dependency waited
for the owner (the desktop-terminals change). Add it to `web/package.json`,
then in `createTerminal` (`web/src/sessions/terminal.ts`):
`term.loadAddon(new Unicode11Addon()); term.unicode.activeVersion = '11'`
(with `allowProposedApi: true`). It changes the phone's terminal too: a
clear improvement there as well.

## Find in a terminal's scrollback

plumb has Ctrl+Shift+F: a find bar over the terminal (`@xterm/addon-search`,
next / previous, the count). Another dependency; the Sessions window's
terminals have Copy all text meanwhile. Start in `TermPanel`
(`web/src/sessions/Terminals.tsx`) and `createTerminal`.

## The worker's Windows build for windowsPty

A Windows worker's terminal tells xterm.js it is behind ConPTY
(`windowsPty: { backend: 'conpty' }`) without the build number - the hub
doesn't know it (`NodeInfo` has `os` only). With the build xterm.js also
turns on its wrapping heuristics for ConPTY before build 21376 (Windows
10). Report the build in the worker's hello (`Node.Info`), pass it through
`useMachines` (`web/src/sessions/Terminals.tsx`) to `TerminalView`.

## Tear a tab out into a window of its own

plumb drags a tab out into a new window and onto another window's tabs.
The Sessions window is one Wails window (`cmd/longarm-tray/shell_wails.go`);
several would need the shell to open more `/sessions` windows and the page
to hand a tab's target (`worker=..&session=..`) to the other one.
