package client

import (
	"testing"
	"time"
)

// A relayed head start (sticky winner) must not keep a LAN tcp leg from
// being tried: it starts with the head leg and wins when it is faster.
func TestRaceRelayedStickyStartsLANLeg(t *testing.T) {
	e := newRaceEnv(t)
	relay := e.serve(300 * time.Millisecond)
	lan := e.serve(0)
	w := Worker{Name: "w1", CertName: "w1", Transport: "tcp", Address: relay.Addr().String(),
		Alt: []Endpoint{{Transport: "tcp", Address: lan.Addr().String()}}}
	old := isLANLeg
	defer func() { isLANLeg = old }()
	isLANLeg = func(ep Endpoint) bool { return ep.Address == lan.Addr().String() }

	e.d.cache.put("w1", CachedLeg{Leg: "tcp://" + relay.Addr().String(), Path: "longnet/relay 100ms (udp 1.2.3.4:7443)", TookMs: 1000, At: time.Now()})
	won, legs, err := e.race(w)
	if err != nil || won.Address != lan.Addr().String() {
		t.Fatalf("relayed sticky: won %v, %v (%s)", won, err, RaceSummary(legs))
	}

	// A direct sticky winner keeps its head start: the LAN leg waits.
	e.d.cache.put("w1", CachedLeg{Leg: "tcp://" + relay.Addr().String(), Path: "tcp/direct 3ms (10.0.0.9:7701)", TookMs: 1000, At: time.Now()})
	won, legs, err = e.race(w)
	if err != nil || won.Address != relay.Addr().String() {
		t.Fatalf("direct sticky: won %v, %v (%s)", won, err, RaceSummary(legs))
	}
	for _, l := range legs {
		if l.Endpoint.Address == lan.Addr().String() && l.Err != "not tried" {
			t.Fatalf("LAN leg dialed during a direct leg's head start: %+v", l)
		}
	}
}

func TestLANTCP(t *testing.T) {
	for ep, want := range map[Endpoint]bool{
		{Transport: "tcp", Address: "192.168.0.94:7701"}:        true,
		{Transport: "tcp", Address: "10.1.2.3:7701"}:            true,
		{Transport: "tcp", Address: "[fd00::5]:7701"}:           true,
		{Transport: "tcp", Address: "[::ffff:10.0.0.1]:7701"}:   true,
		{Transport: "tcp", Address: "100.101.102.103:7701"}:     false, // tailnet
		{Transport: "tcp", Address: "[fd7a:115c:a1e0::1]:7701"}: false, // tailnet ULA
		{Transport: "tcp", Address: "203.0.113.7:7701"}:         false,
		{Transport: "tcp", Address: "127.0.0.1:7701"}:           false,
		{Transport: "longnet", Address: "10.0.0.1:7443"}:        false,
	} {
		if got := lanTCP(ep); got != want {
			t.Errorf("%v: %v, want %v", ep, got, want)
		}
	}
}
