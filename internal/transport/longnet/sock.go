package longnet

import (
	"errors"
	"net"
	"os"
	"runtime"
	"strconv"
	"sync"
	"syscall"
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
	// An ephemeral IPv4 port may be taken on IPv6 (by another socket, or
	// between the two binds): a new pair, a few times.
	tries := 1
	if port == "0" {
		tries = 5
	}
	var v4 net.PacketConn
	for i := 0; i < tries; i++ {
		if v4, err = net.ListenPacket("udp4", net.JoinHostPort("", port)); err != nil {
			return nil, err
		}
		p := strconv.Itoa(v4.LocalAddr().(*net.UDPAddr).Port)
		v6, err := net.ListenPacket("udp6", net.JoinHostPort("", p)) // IPV6_V6ONLY
		if err == nil {
			return newSplitConn(v4, v6), nil
		}
		if !errors.Is(err, syscall.EADDRINUSE) || i == tries-1 {
			// no IPv6 here (or the port stays taken): IPv4 only - the
			// node then lists IPv4 candidates only
			return newSplitConn(v4, nil), nil
		}
		v4.Close()
	}
	return nil, err // not reached
}

// splitConn is one net.PacketConn over an IPv4 socket and an optional
// IPv6-only one on the same port: sends go by the destination's family,
// what either receives comes out of ReadFrom. Each socket is read by a pump
// of its own, which deals with its own errors (Windows reports ICMP errors
// of earlier sends as reads; a socket closed under it ends its pump only):
// ReadFrom sees datagrams, and net.ErrClosed once Close was called.
type splitConn struct {
	v4, v6 net.PacketConn
	in     chan datagram
	done   chan struct{}
	once   sync.Once
	pumps  sync.WaitGroup
	rdl    *deadline
}

type datagram struct {
	buf  *[]byte
	n    int
	from net.Addr
}

func newSplitConn(v4, v6 net.PacketConn) *splitConn {
	c := &splitConn{v4: v4, v6: v6, in: make(chan datagram, 64), done: make(chan struct{}), rdl: newDeadline()}
	for _, pc := range []net.PacketConn{v4, v6} {
		if pc == nil {
			continue
		}
		if uc, ok := pc.(*net.UDPConn); ok { // what quic-go asks for; best effort
			uc.SetReadBuffer(7 << 20)
			uc.SetWriteBuffer(7 << 20)
		}
		c.pumps.Add(1)
		go c.pump(pc)
	}
	return c
}

// pump reads one socket into c.in until it or c is closed.
func (c *splitConn) pump(pc net.PacketConn) {
	defer c.pumps.Done()
	errs := 0
	for {
		bp := getBuf()
		n, from, err := pc.ReadFrom(*bp)
		if err != nil {
			putBuf(bp)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-c.done:
				return
			default:
			}
			if errs++; errs > 100 {
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		errs = 0
		select {
		case c.in <- datagram{buf: bp, n: n, from: from}:
		case <-c.done:
			putBuf(bp)
			return
		}
	}
}

func (c *splitConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case <-c.done: // closed wins over what is still queued
		return 0, nil, net.ErrClosed
	default:
	}
	select {
	case d := <-c.in:
		n := copy(p, (*d.buf)[:d.n])
		putBuf(d.buf)
		return n, d.from, nil
	case <-c.done:
		return 0, nil, net.ErrClosed
	case <-c.rdl.wait():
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
// interfaces' addresses of both families as candidates (0.0.0.0: IPv4
// only, without an IPv6 socket).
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
		c.pumps.Wait()
		for { // the buffers still queued back to the pool
			select {
			case d := <-c.in:
				putBuf(d.buf)
				continue
			default:
			}
			break
		}
	})
	return err
}

func (c *splitConn) SetDeadline(t time.Time) error {
	c.rdl.set(t)
	return c.SetWriteDeadline(t)
}

// SetReadDeadline: for ReadFrom (the sockets themselves keep reading).
func (c *splitConn) SetReadDeadline(t time.Time) error {
	c.rdl.set(t)
	return nil
}

func (c *splitConn) SetWriteDeadline(t time.Time) error {
	err := c.v4.SetWriteDeadline(t)
	if c.v6 != nil {
		if e := c.v6.SetWriteDeadline(t); err == nil {
			err = e
		}
	}
	return err
}
