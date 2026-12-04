# Several hubs (docs/multi-hub.md)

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

## Worker instances and the MSI uninstall

MSI uninstall removes the primary's service and session task only;
instance services and tasks stay, pointing at a deleted longarmd.exe. The
uninstall custom action could run `longarmd instance units` (as the deb's
prerm does) and remove them - the session tasks it can find by name
(`msiupgrade.TasksWithPrefix`, as the upgrade's restart does).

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
