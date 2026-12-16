package longnet

import (
	"errors"
	"net"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// A node binds one dual-stack socket ("udp" on a wildcard: [::]:port) and
// reaches IPv4 peers through it with IPv4-mapped addresses. macOS routes
// those through the IPv6 stack, which can't use an interface-scoped route:
// with a VPN or proxy (a utun) owning the default route, the LAN route
// (192.168.0/24 on en0, scoped) is out of reach and sendto(::ffff:<LAN
// address>) fails "no route to host" - while a plain IPv4 socket gets
// there. The Mac's pings to peers on its own LAN never left, and every path
// stayed on the relay (TCP to the same address worked: each TCP connection
// has a socket of its own family). So on macOS a wildcard bind takes two
// sockets on one port, an IPv4 one and an IPv6-only one, as splitConn.

// splitSockets: wildcard binds use splitConn (a var for tests).
var splitSockets = runtime.GOOS == "darwin"

// listenNode opens the node's socket: bind as given, or on macOS for a
// wildcard bind an IPv4 and an IPv6-only socket on one port.
func listenNode(bind string) (net.PacketConn, error) {
	host, port, err := net.SplitHostPort(bind)
	if err != nil || !splitSockets || (host != "" && host != "0.0.0.0" && host != "::") {
		return net.ListenPacket("udp", bind)
	}
	v4, err := net.ListenPacket("udp4", net.JoinHostPort("", port))
	if err != nil {
		return net.ListenPacket("udp", bind)
	}
	p := strconv.Itoa(v4.LocalAddr().(*net.UDPAddr).Port)
	v6, err := net.ListenPacket("udp6", net.JoinHostPort("", p)) // IPV6_V6ONLY
	if err != nil {
		v6 = nil // no IPv6 here (or the port is taken there): IPv4 only
	}
	return newSplitConn(v4, v6), nil
}

// splitConn is one net.PacketConn over an IPv4 socket and an optional
// IPv6-only one on the same port: sends go by the destination's family,
// what either receives comes out of ReadFrom.
type splitConn struct {
	v4, v6 net.PacketConn
	in     chan datagram
	done   chan struct{}
	once   sync.Once
	rdl    atomic.Value // time.Time: the read deadline
}

type datagram struct {
	buf  *[]byte
	n    int
	from net.Addr
	err  error
}

func newSplitConn(v4, v6 net.PacketConn) *splitConn {
	c := &splitConn{v4: v4, v6: v6, in: make(chan datagram, 64), done: make(chan struct{})}
	for _, pc := range []net.PacketConn{v4, v6} {
		if pc == nil {
			continue
		}
		if uc, ok := pc.(*net.UDPConn); ok { // what quic-go asks for; best effort
			uc.SetReadBuffer(7 << 20)
			uc.SetWriteBuffer(7 << 20)
		}
		go c.pump(pc)
	}
	return c
}

// pump reads one socket into c.in until it is closed.
func (c *splitConn) pump(pc net.PacketConn) {
	for {
		bp := getBuf()
		n, from, err := pc.ReadFrom(*bp)
		select {
		case c.in <- datagram{buf: bp, n: n, from: from, err: err}:
		case <-c.done:
			putBuf(bp)
			return
		}
		if err != nil && errors.Is(err, net.ErrClosed) {
			return
		}
	}
}

func (c *splitConn) ReadFrom(p []byte) (int, net.Addr, error) {
	var timeout <-chan time.Time
	if dl, _ := c.rdl.Load().(time.Time); !dl.IsZero() {
		t := time.NewTimer(time.Until(dl))
		defer t.Stop()
		timeout = t.C
	}
	select {
	case d := <-c.in:
		n := copy(p, (*d.buf)[:d.n])
		putBuf(d.buf)
		return n, d.from, d.err
	case <-c.done:
		return 0, nil, net.ErrClosed
	case <-timeout:
		return 0, nil, os.ErrDeadlineExceeded
	}
}

func (c *splitConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	ua, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, &net.OpError{Op: "write", Net: "udp", Addr: addr, Err: errors.New("not a UDP address")}
	}
	if ip4 := ua.IP.To4(); ip4 != nil {
		return c.v4.WriteTo(p, &net.UDPAddr{IP: ip4, Port: ua.Port})
	}
	if c.v6 == nil {
		return 0, &net.OpError{Op: "write", Net: "udp6", Addr: addr, Err: errors.New("no IPv6 socket")}
	}
	return c.v6.WriteTo(p, addr)
}

// LocalAddr is the wildcard IPv6 address on the port: the node lists its
// interfaces' addresses of both families as candidates.
func (c *splitConn) LocalAddr() net.Addr {
	port := c.v4.LocalAddr().(*net.UDPAddr).Port
	if c.v6 == nil {
		return &net.UDPAddr{IP: net.IPv4zero, Port: port}
	}
	return &net.UDPAddr{IP: net.IPv6unspecified, Port: port}
}

func (c *splitConn) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
		err = c.v4.Close()
		if c.v6 != nil {
			c.v6.Close()
		}
	})
	return err
}

func (c *splitConn) each(f func(net.PacketConn) error) error {
	err := f(c.v4)
	if c.v6 != nil {
		if e := f(c.v6); err == nil {
			err = e
		}
	}
	return err
}

func (c *splitConn) SetDeadline(t time.Time) error {
	c.rdl.Store(t)
	return c.SetWriteDeadline(t)
}

// SetReadDeadline: for ReadFrom (the sockets themselves read on).
func (c *splitConn) SetReadDeadline(t time.Time) error {
	c.rdl.Store(t)
	return nil
}

func (c *splitConn) SetWriteDeadline(t time.Time) error {
	return c.each(func(pc net.PacketConn) error { return pc.SetWriteDeadline(t) })
}
