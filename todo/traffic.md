# todo: traffic accounting

The hub keeps its traffic per hour, kind, user and node
(internal/hub/traffichistory.go, docs/usage.md "Traffic history"), served
as JSON by `GET /api/traffic/history` and on the panel's Traffic page
(web/src/panel/TrafficPage.tsx).

## A CLI and the live view

`longarm traffic --days 30 --by user` (a gRPC method mirroring the HTTP
one, for exports and scripts); and on the Traffic page the live `GET
/api/traffic` for "who is it right now" (the history lags a minute and
has no rates).

## Between machines: what isn't counted

Kind `p2p` (internal/longarmd/peertraffic.go) counts the gRPC
connections a worker accepts. Not in it: the worker's SSH listeners
(`longarmd.go`, served outside gRPC - off in per-user mode), and a
report that couldn't be sent (a hub session ending) is not repeated. A
longnet connection's bytes go to the path it has when they flow; the
split counts bytes after TLS, not QUIC packets (longnet/node.go
`writePath` counts packets per path, not per peer).

## Headers and TLS

`http` counts bodies, `grpc` payloads: headers, TLS and QUIC framing are
not in it, so the hub's real egress is somewhat more (nginx's
`$bytes_sent` or the cloud's bill is the reference).
