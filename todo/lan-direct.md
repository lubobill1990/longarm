# todo: direct paths on the LAN

## Wildcard endpoints after an interface change

A wildcard listener (`tcp://0.0.0.0:7701`) is advertised as the machine's
LAN addresses (`clientEndpoints`, `internal/longarmd/hubagent.go`), read
when the hello is built. A new address while the hub session stays up
(a Mac joining Wi-Fi while its hub link runs over Ethernet, a DHCP change
on a second interface) reaches the hub only with the next hello (a
reconnect, a relay or tailnet change). Compare the expanded endpoints
periodically, or on an interface change, and `rehello()` when they differ.

## Port links and loopback endpoints

Port links dial the target worker from `a.TargetEndpoints`
(`internal/longarmd/portlinks.go`) without `client.ReachableEndpoints`, so
a target's loopback endpoint can dial the source worker itself (a
handshake that fails, then the next leg); the joined endpoint list is also
the connection key, so a reordered list retires reusable connections.
Filter with the target's hostname and key by the sorted list.
