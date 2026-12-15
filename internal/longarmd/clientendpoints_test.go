package longarmd

import (
	"net/netip"
	"reflect"
	"testing"
)

func TestClientEndpointsWildcard(t *testing.T) {
	old := interfaceAddrs
	defer func() { interfaceAddrs = old }()
	interfaceAddrs = func() []netip.Addr {
		return []netip.Addr{
			netip.MustParseAddr("fe80::1"),         // link-local
			netip.MustParseAddr("203.0.113.7"),     // public: after the LAN ones
			netip.MustParseAddr("192.168.0.94"),    // LAN
			netip.MustParseAddr("100.101.102.103"), // tailnet: its own leg
			netip.MustParseAddr("2001:db8::5"),     // global v6
			netip.MustParseAddr("169.254.83.107"),  // link-local v4
			netip.MustParseAddr("10.1.2.3"),        // LAN
			netip.MustParseAddr("192.168.0.94"),    // the same, on another interface
		}
	}
	for _, c := range []struct {
		in, want []string
	}{
		{[]string{"tcp://0.0.0.0:7701", "longnet://hub:7443?name=mac"},
			[]string{"tcp://192.168.0.94:7701", "tcp://10.1.2.3:7701", "tcp://203.0.113.7:7701", "longnet://hub:7443?name=mac", "tcp://127.0.0.1:7701"}},
		{[]string{"tcp://[::]:7701"},
			[]string{"tcp://192.168.0.94:7701", "tcp://10.1.2.3:7701", "tcp://203.0.113.7:7701", "tcp://[2001:db8::5]:7701", "tcp://127.0.0.1:7701"}},
		{[]string{"tcp://:7701"},
			[]string{"tcp://192.168.0.94:7701", "tcp://10.1.2.3:7701", "tcp://203.0.113.7:7701", "tcp://[2001:db8::5]:7701", "tcp://127.0.0.1:7701"}},
		{[]string{"tcp://127.0.0.1:7701", "tcp://192.168.0.94:7701", "ssh+tcp://0.0.0.0:2222"},
			[]string{"tcp://192.168.0.94:7701", "tcp://127.0.0.1:7701"}},
	} {
		if got := clientEndpoints(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v:\n got %v\nwant %v", c.in, got, c.want)
		}
	}
}

func TestLanAddrsAtMost8(t *testing.T) {
	old := interfaceAddrs
	defer func() { interfaceAddrs = old }()
	interfaceAddrs = func() []netip.Addr {
		var out []netip.Addr
		for i := range 12 {
			out = append(out, netip.AddrFrom4([4]byte{10, 0, 0, byte(i + 1)}))
		}
		return out
	}
	if got := lanAddrs(true); len(got) != 8 || got[0] != netip.MustParseAddr("10.0.0.1") {
		t.Fatalf("lanAddrs: %v", got)
	}
}
