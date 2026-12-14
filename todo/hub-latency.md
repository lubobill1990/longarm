# todo: the CLI and the hub over a slow link

## CLI commands through the daemon's hub connection

Every `longarm` command that asks the hub dials it itself: TCP, TLS with
the client certificate and HTTP/2 before the first call. Behind a 0.4 s
round-trip link (VPN, Global Secure Access) that alone is 1.2-1.7 s, often
more, of the 2.2-2.7 s `longarm ls` takes; the hub's answer is 0.6 s.
`longarm daemon` already holds a connection to the same hub. Asking the
daemon for the node list (a local call, `pb.LocalClient`, next to `Pool`)
would make `longarm ls` and the other read-only hub calls cost one hub
round trip. Start at `session.hubNodes` / `optionalHub` (cmd/longarm/hub.go)
and the daemon's hub connection (cmd/longarm/daemon.go); the cached node
list must stay as fresh as the hub's answer (state, metrics).

## longarm ls dials every cached worker after 250 ms

`lsHubGrace` (cmd/longarm/workers.go) starts dialling every worker from
the hub cache when the hub hasn't answered within 250 ms - always, over a
slow link, where the hub needs a second or more. The dials are cancelled
once the hub answers, but each costs the workers and relays a connection
attempt per `longarm ls`. The grace could end when the hub has answered
something (`hubclient.Conn` knows when it last heard from the hub) or when
the connect fails, instead of after a fixed 250 ms - at the price of a
later fallback when the hub is a black hole.

## Cached endpoints of unreachable workers

A worker that stopped answering keeps its cached legs: `longarm ls` waits
for all of them to fail (about 5 s) before it prints its error row. Seen:
three workers whose only TCP leg was `127.0.0.1:7701` (another worker's
port forward on the client), so the TLS name check failed, and whose
longnet legs had no peer on the relay. Dropping legs that failed for long,
or a shorter probe timeout for workers the hub (or the cache) has seen
offline, would keep them from holding up the list.
