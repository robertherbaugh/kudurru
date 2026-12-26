package oswin

import (
	"net/netip"
	"slices"
	"testing"
)

func TestHolders(t *testing.T) {
	var table []socket
	for i, s := range []string{"127.0.0.55:53", "0.0.0.0:53", "127.0.0.55:5353", "172.20.0.1:53", "127.0.0.56:53", "0.0.0.0:53", "[::]:53", "127.0.0.55:53"} {
		table = append(table, socket{netip.MustParseAddrPort(s), uint32(100 + i)})
	}
	table = append(table, socket{netip.MustParseAddrPort("127.0.0.55:53"), 100}) // TCP of the first
	if got := holders(table, addrs("127.0.0.55"), 107); !slices.Equal(got, []uint32{100, 101, 105}) {
		t.Errorf("holders: %v", got)
	}
	if got := holders(table, addrs("127.0.0.55", "127.0.0.56"), 100); !slices.Equal(got, []uint32{101, 104, 105, 107}) {
		t.Errorf("holders: %v", got)
	}
}
