# todo: traffic accounting

The hub keeps its traffic per hour, kind, user and node
(internal/hub/traffichistory.go, docs/usage.md "Traffic history"), served
as JSON by `GET /api/traffic/history`.

## A panel page

Nobody reads JSON: the panel (web/src/panel/) needs a "Traffic" page -
a user's own bytes per day and kind; for administrators every user's,
ranked, with the egress estimate of `[traffic] egress_usd_per_gb`, and
the live `GET /api/traffic` for "who is it right now". A CLI next to it
(`longarm admin traffic --days 30 --by user`) for exports.

## Direct paths between nodes

What nodes send each other directly (exec, cp, handoff, port links over
`tcp/direct`) costs the hub nothing, but it is what users actually move.
longarmd counts only port links (internal/longarmd/portlinks.go
`BytesSent`/`BytesReceived`). Nodes would count every connection of
longnet by peer and path (direct or relay) and report the growth with
their metrics (a new field: the gRPC API only grows); the hub stores it
as kind `p2p` (attributed like the node's other bytes).

## Headers and TLS

`http` counts bodies, `grpc` payloads: headers, TLS and QUIC framing are
not in it, so the hub's real egress is somewhat more (nginx's
`$bytes_sent` or the cloud's bill is the reference).
