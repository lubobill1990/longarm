package longarmd

// Peer traffic: the bytes of the connections other nodes open to this
// worker - clients (exec, attach, cp, handoff, forwards) and other
// workers' port links - per peer and path, for the hub's traffic history
// (kind p2p). Counted where connections are accepted (conntrack's Count,
// after TLS), so every node-to-node connection is counted once: by the
// worker it reaches. Loopback connections (a CLI on this machine) move
// nothing over a network and are left out. The hub gets the growth every
// peerTrafficEvery (NodeReport.peer_traffic); a report that can't be sent
// is not repeated.

import (
	"crypto/x509"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"longarm/internal/conntrack"
	"longarm/internal/pki"
	"longarm/internal/transport"
	pb "longarm/proto/longarm/v1"
)

// peerTrafficEvery is how often the growth goes to the hub (variable for tests).
var peerTrafficEvery = 30 * time.Second

type peerKey struct{ peer, peerID, path string }

type peerCounter struct{ in, out atomic.Uint64 }

// peerTraffic is the worker's per peer and path counters.
type peerTraffic struct {
	mu   sync.Mutex
	rows map[peerKey]*peerCounter
	sent map[peerKey][2]uint64 // what the hub was sent
}

func newPeerTraffic() *peerTraffic {
	return &peerTraffic{rows: map[peerKey]*peerCounter{}, sent: map[peerKey][2]uint64{}}
}

func (t *peerTraffic) counter(k peerKey) *peerCounter {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.rows[k]
	if c == nil {
		c = &peerCounter{}
		t.rows[k] = c
	}
	return c
}

// livePath: longnet connections know their path, which may change (a
// relayed connection that finds a direct one).
type livePath interface{ PathInfo() transport.PathInfo }

// tailnetRange is where tailnet addresses are (Tailscale, Headscale).
var tailnetRange = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// meter is conntrack's Count: a meter for a connection from another node
// (nil for loopback and certificates without an identity).
func (t *peerTraffic) meter(cert *x509.Certificate, raw net.Conn) conntrack.Meter {
	var ap netip.AddrPort
	if a := raw.RemoteAddr(); a != nil {
		ap, _ = netip.ParseAddrPort(a.String())
	}
	if ap.Addr().Unmap().IsLoopback() {
		return nil
	}
	id, err := pki.IdentityFromCert(cert)
	if err != nil || id.Role == pki.RoleHub { // the hub counts its own
		return nil
	}
	m := &peerMeter{t: t, peer: id.String(), peerID: id.ID, static: "tcp"}
	if lp, ok := raw.(livePath); ok {
		m.live = lp
	} else {
		for _, p := range tailnetRange {
			if p.Contains(ap.Addr().Unmap()) {
				m.static = "tailnet"
			}
		}
	}
	return m
}

type peerSlot struct {
	path string
	c    *peerCounter
}

// peerMeter counts one connection, on the counter of its current path.
type peerMeter struct {
	t            *peerTraffic
	peer, peerID string
	static       string   // the path of a connection without a live one
	live         livePath // nil: static
	cur          atomic.Pointer[peerSlot]
}

func (m *peerMeter) counter() *peerCounter {
	path := m.static
	if m.live != nil {
		path = string(m.live.PathInfo().Kind)
	}
	if s := m.cur.Load(); s != nil && s.path == path {
		return s.c
	}
	c := m.t.counter(peerKey{peer: m.peer, peerID: m.peerID, path: path})
	m.cur.Store(&peerSlot{path: path, c: c})
	return c
}

func (m *peerMeter) Read(n int)  { m.counter().in.Add(uint64(n)) }
func (m *peerMeter) Write(n int) { m.counter().out.Add(uint64(n)) }

// growth is what the counters grew since the last call (nil: nothing).
func (t *peerTraffic) growth() *pb.PeerTraffic {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*pb.PeerBytes
	for k, c := range t.rows {
		in, o := c.in.Load(), c.out.Load()
		s := t.sent[k]
		if in == s[0] && o == s[1] {
			continue
		}
		out = append(out, &pb.PeerBytes{Peer: k.peer, PeerId: k.peerID, Path: k.path, BytesIn: in - s[0], BytesOut: o - s[1]})
		t.sent[k] = [2]uint64{in, o}
	}
	if len(out) == 0 {
		return nil
	}
	return &pb.PeerTraffic{Peers: out}
}
