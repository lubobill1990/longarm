# Several hubs (docs/multi-hub.md)

## The tray switches between hubs

The tray shows one hub: the config dir it was started with
(`--config-dir`, internal/tray `Options.LongarmConfigDir`). It should list
the hubs (`client.ListHubs`), switch between them (the window, machine list
and notifications follow; every signed-in hub's daemon keeps running) and
add one through its sign-in into a new hub dir (`client.AddHub`).
docs/multi-hub.md section 5. Start: internal/tray/controller.go (the
daemon it follows, `daemon.addr`), internal/tray/server.go, the sign-in in
internal/signin.

## The phone app signs in to several hubs

`internal/mobile` keeps one config dir (`ConfigDir(filesDir)`) and one hub
connection (`Core.session`). It should use the hub layout below that dir,
one connection per signed-in hub, `/mapi/hubs` to list / add / select, and
a hub switcher in the app (mobile/app/www). docs/multi-hub.md section 5.

## `<worker>@<hub>` in the MCP tools

`longarm mcp` works with the hub it was started for (`--hub`); its tools'
worker arguments don't take `w1@work`. Needs one session per hub in
cmd/longarm/mcp.go, or a refusal naming `longarm --hub <hub> mcp`.

## Operations between two hubs

`cp`, `handoff`, `link create` and `speedtest` between workers of two hubs
are refused (one command, one hub): their workers trust one hub's CA. A
copy could go through the client (get from one, put to the other); a
handoff needs both ends to trust each other's endorsements.

## A worker for two hubs

A second `longarmd` for another hub works by hand (another service name,
data dir and listen port, as the admin worker does). A supported setup
needs: one owner of updates for the one installed copy (two hubs on
different versions or channels would update it back and forth);
toolchain profiles of two hubs on one machine; the remote-desktop drivers
shared; another `[isolation] account_prefix` with per-user isolation (two
hubs' `bob`s are not the same person); the tray managing two workers.
docs/multi-hub.md section 6.
