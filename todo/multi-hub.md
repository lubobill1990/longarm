# Several hubs (docs/multi-hub.md)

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
