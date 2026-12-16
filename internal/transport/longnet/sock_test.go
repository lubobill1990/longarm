package longnet

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// splitConn: IPv4 and IPv6 datagrams both ways over one port, the wildcard
// IPv6 address as its own, and Close ends ReadFrom.
func TestSplitConn(t *testing.T) {
	old := splitSockets
	splitSockets = true
	defer func() { splitSockets = old }()
	a, err := listenNode(":0")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	sc, ok := a.(*splitConn)
	if !ok {
		t.Fatalf("listenNode gave a %T", a)
	}
	port := a.LocalAddr().(*net.UDPAddr).Port
	if sc.v6 != nil && !a.LocalAddr().(*net.UDPAddr).IP.Equal(net.IPv6unspecified) {
		t.Fatalf("LocalAddr %v", a.LocalAddr())
	}
	peers := []string{"127.0.0.1"}
	if sc.v6 != nil {
		peers = append(peers, "::1")
	}
	for _, host := range peers {
		b, err := net.ListenPacket("udp", net.JoinHostPort(host, "0"))
		if err != nil {
			t.Skipf("%s: %v", host, err)
		}
		// b -> a, then a answers to where it came from
		dst := &net.UDPAddr{IP: net.ParseIP(host), Port: port}
		if _, err := b.WriteTo([]byte("ping "+host), dst); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64)
		a.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, from, err := a.ReadFrom(buf)
		if err != nil || string(buf[:n]) != "ping "+host {
			t.Fatalf("%s: read %q from %v: %v", host, buf[:n], from, err)
		}
		if _, err := a.WriteTo([]byte("pong"), from); err != nil {
			t.Fatalf("%s: write to %v: %v", host, from, err)
		}
		b.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err = b.ReadFrom(buf)
		if err != nil || string(buf[:n]) != "pong" {
			t.Fatalf("%s: answer %q: %v", host, buf[:n], err)
		}
		b.Close()
	}
	// Nothing to read: the deadline ends ReadFrom; cleared, it waits again.
	a.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, _, err := a.ReadFrom(make([]byte, 8)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	a.SetReadDeadline(time.Time{})
	// An IPv4-mapped destination goes out of the IPv4 socket.
	if _, err := a.WriteTo([]byte{0}, &net.UDPAddr{IP: net.ParseIP("::ffff:127.0.0.1"), Port: 9}); err != nil {
		t.Fatalf("IPv4-mapped: %v", err)
	}
	a.Close()
	if _, _, err := a.ReadFrom(make([]byte, 8)); err == nil {
		t.Fatal("ReadFrom after Close")
	}
}
