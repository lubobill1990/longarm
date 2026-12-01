# Several hubs (docs/multi-hub.md)

## The tray's notifications from hubs not shown

The tray's controller follows the daemon of the hub shown only
(internal/tray/controller.go `Run`): a job finishing or a worker going
offline on another hub is not announced until that hub is shown. It could
watch every signed-in hub's daemon (one `Rules` each) and name the hub in
the notification.

## Removing a hub from the tray

The tray adds hubs but can't remove one: `longarm --hub <name> leave`, then
`longarm hub rm <name>`. Sign out on another hub's Account tab leaves it
(the hub dir stays, not signed in). A "Remove this hub" next to it would
do both.

## `<worker>@<hub>` in the MCP tools

`longarm mcp` works with the hub it was started for (`--hub`); its tools'
worker arguments don't take `w1@work`. Needs one session per hub in
cmd/longarm/mcp.go, or a refusal naming `longarm --hub <hub> mcp`.

## Operations between two hubs

`cp`, `handoff`, `link create` and `speedtest` between workers of two hubs
are refused (one command, one hub): their workers trust one hub's CA. A
copy could go through the client (get from one, put to the other); a
handoff needs both ends to trust each other's endorsements.

## Worker instances in the tray

The tray shows and signs in the primary worker only (`Options.LongarmdDataDir`,
internal/tray WorkerTab): instances are `longarmd instance` on the command
line. The tray could list the registry (`longarmd.AllInstances`), show each
instance's state and hub, and add one: `instance add`, its sign-in (client
sign-in's flow with an instance `DataDir` and an explicit hub), install as
a session task. docs/multi-hub.md section 6.

## Worker instances and the MSI

- MSI uninstall removes the primary's service and session task only;
  instance services and tasks stay, pointing at a deleted longarmd.exe.
  The uninstall custom action could run `longarmd instance units` (as the
  deb's prerm does) and remove them.
- An MSI upgrade restarts instance services (machine registry), but not a
  session-mode instance's task: those are in the user's own registry
  (`~/.longarm-instances.json`), which the SYSTEM-run installer doesn't
  read; the task's 5-minute repetition brings it back. Recording session
  instances in the machine registry too (the elevated install step) would
  let `msiupgrade.Restart` run them at once.

## Instances and machine-wide services

- `longarm worker update` on an instance says self-update is off; the
  Longarm Update service installs from the hub the MSI recorded only. An
  instance's owner can't update the machine from their hub.
- The remote-desktop service accepts the SIDs in HKLM
  `Software\Longarm\Desktop\Clients`: an instance running as another
  account needs `longarmd desktop-service install --client` for it; the
  virtual display is last-writer-wins between two viewers.
- Each instance reports the whole machine's CPU and memory to its hub, so
  two hubs may both fill it; per-instance limits (`limits.json`) keep them
  apart by hand.
