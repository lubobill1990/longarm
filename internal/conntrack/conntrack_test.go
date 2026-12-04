package conntrack

import (
	"io"
	"net"
	"testing"
)

type meter struct{ in, out int }

func (m *meter) Read(n int)  { m.in += n }
func (m *meter) Write(n int) { m.out += n }

// A tracked connection with a meter counts what it reads and writes.
func TestConnCounts(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	m := &meter{}
	c := &conn{Conn: a, t: New(), m: m}
	go func() {
		b.Write([]byte("hello"))
		io.ReadFull(b, make([]byte, 3))
	}()
	if _, err := io.ReadFull(c, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if m.in != 5 || m.out != 3 {
		t.Fatalf("counted %+v", m)
	}
	// no meter: nothing to count, nothing breaks
	c2 := &conn{Conn: b, t: New()}
	go a.Read(make([]byte, 1))
	if _, err := c2.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
}
