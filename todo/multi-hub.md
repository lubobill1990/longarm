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

## A progress line for cp between two hubs

`longarm cp` between two hubs (cmd/longarm/cphubs.go) prints a summary at
the end, but no running progress like the worker-to-worker copy's
(`copyLine`): a large tree shows nothing until done. `relayFile` could
report files and bytes the same way (stderr a terminal, not --quiet).

## A worker for two hubs

A second `longarmd` for another hub works by hand (another service name,
data dir and listen port, as the admin worker does). A supported setup
needs: one owner of updates for the one installed copy (two hubs on
different versions or channels would update it back and forth);
toolchain profiles of two hubs on one machine; the remote-desktop drivers
shared; another `[isolation] account_prefix` with per-user isolation (two
hubs' `bob`s are not the same person); the tray managing two workers.
docs/multi-hub.md section 6.
