package hubclient

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"longarm/internal/pki"
)

// slowLink forwards to target with every chunk held for oneWay in each
// direction: a hub behind a VPN or a tunnel to another continent.
func slowLink(t *testing.T, target string, oneWay time.Duration) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	pipe := func(dst, src net.Conn) {
		defer dst.Close()
		buf := make([]byte, 64<<10)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				time.Sleep(oneWay)
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", target)
			if err != nil {
				c.Close()
				continue
			}
			go pipe(s, c)
			go pipe(c, s)
		}
	}()
	return ln.Addr().String()
}

// blackHole accepts connections and never answers: a hub that is down
// behind something that still completes TCP (a tunnel, dropped packets).
func blackHole(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	done := make(chan struct{})
	t.Cleanup(func() {
		ln.Close()
		<-done
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			c.Close()
		}
	})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
			go io.Copy(io.Discard, c)
		}
	}()
	return ln.Addr().String()
}

func tlsHub(t *testing.T) string {
	t.Helper()
	ca := testCA(t)
	certPEM, keyPEM, err := ca.Issue(pki.IssueOptions{Role: pki.RoleHub, Name: "hub", Hosts: []string{"127.0.0.1"}, Validity: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(append(certPEM, ca.CertPEM...), keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})))
	go s.Serve(ln)
	t.Cleanup(s.Stop)
	return ln.Addr().String()
}

func dialTest(t *testing.T, addr string) *Conn {
	t.Helper()
	c, err := dial(addr, &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"}, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// A hub that answers but takes longer than the short timeout to finish
// connecting is waited for (up to max); one that sends nothing still costs
// the short timeout alone. The link: 0.6 s round trips, so the hub's first
// answer comes within the 1 s timeout and the connect (TCP, TLS, HTTP/2)
// after it - as with 0.4 s round trips and the CLI's 1.5 s.
func TestWaitReadyOrHeard(t *testing.T) {
	t.Parallel()
	const short, max, oneWay = time.Second, 10 * time.Second, 300 * time.Millisecond
	hub := tlsHub(t)

	// The plain wait gives up on the slow link: the case this is for.
	if err := dialTest(t, slowLink(t, hub, oneWay)).WaitReady(context.Background(), short); err == nil {
		t.Fatal("WaitReady: the slow link connected within the short timeout - it isn't slow enough")
	}

	start := time.Now()
	if err := dialTest(t, slowLink(t, hub, oneWay)).WaitReadyOrHeard(context.Background(), short, max); err != nil {
		t.Fatalf("slow link: %v (after %s)", err, time.Since(start).Round(time.Millisecond))
	}
	t.Logf("slow link connected in %s", time.Since(start).Round(time.Millisecond))

	start = time.Now()
	err := dialTest(t, blackHole(t)).WaitReadyOrHeard(context.Background(), short, max)
	took := time.Since(start)
	if err == nil {
		t.Fatal("black hole: connected")
	}
	if took > short+time.Second {
		t.Fatalf("black hole: gave up after %s, want about %s", took, short)
	}

	// A near hub: no different from WaitReady.
	if err := dialTest(t, hub).WaitReadyOrHeard(context.Background(), short, max); err != nil {
		t.Fatalf("near hub: %v", err)
	}
}
