package longarmd

import (
	"crypto/x509"
	"net"
	"net/url"
	"testing"

	"longarm/internal/pki"
	"longarm/internal/transport"
)

type addrConn struct {
	net.Conn
	remote string
}

func (c addrConn) RemoteAddr() net.Addr {
	a, _ := net.ResolveTCPAddr("tcp", c.remote)
	return a
}

type liveConn struct {
	addrConn
	kind *transport.PathKind
}

func (c liveConn) PathInfo() transport.PathInfo { return transport.PathInfo{Kind: *c.kind} }

func certOf(id pki.Identity) *x509.Certificate {
	return &x509.Certificate{URIs: []*url.URL{pki.IdentityURI(id)}}
}

// TestPeerTraffic: connections from other nodes count per peer and path
// (a longnet connection on its live path, a tailnet address as tailnet,
// another as tcp); loopback and the hub don't count; growth reports only
// what grew.
func TestPeerTraffic(t *testing.T) {
	pt := newPeerTraffic()
	alice := certOf(pki.Identity{Role: pki.RoleClient, Name: "alice-laptop", User: "alice"})
	if pt.meter(alice, addrConn{remote: "127.0.0.1:5000"}) != nil || pt.meter(alice, addrConn{remote: "[::1]:5000"}) != nil {
		t.Fatal("loopback counted")
	}
	if pt.meter(certOf(pki.Identity{Role: pki.RoleHub, Name: "hub"}), addrConn{remote: "20.1.2.3:443"}) != nil {
		t.Fatal("the hub counted")
	}
	kind := transport.PathRelay
	ln := pt.meter(alice, liveConn{addrConn{remote: "20.1.2.3:443"}, &kind})
	ln.Read(100)
	ln.Write(1000)
	kind = transport.PathDirect // the connection found a direct path
	ln.Write(5000)
	pt.meter(alice, addrConn{remote: "100.101.102.103:443"}).Write(7)
	wb := certOf(pki.Identity{Role: pki.RoleWorker, Name: "wb"})
	pt.meter(wb, addrConn{remote: "192.0.2.9:443"}).Read(3)

	got := map[string][2]uint64{}
	for _, b := range pt.growth().GetPeers() {
		got[b.Peer+" "+b.Path] = [2]uint64{b.BytesIn, b.BytesOut}
	}
	want := map[string][2]uint64{
		"client/alice-laptop relay": {100, 1000}, "client/alice-laptop direct": {0, 5000},
		"client/alice-laptop tailnet": {0, 7}, "worker/wb tcp": {3, 0},
	}
	if len(got) != len(want) {
		t.Fatalf("growth %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %v, want %v", k, got[k], v)
		}
	}
	if g := pt.growth(); g != nil {
		t.Fatalf("nothing grew, reported %v", g)
	}
	ln.Read(1)
	if g := pt.growth().GetPeers(); len(g) != 1 || g[0].BytesIn != 1 || g[0].BytesOut != 0 || g[0].Path != "direct" {
		t.Fatalf("second growth %v", g)
	}
}
