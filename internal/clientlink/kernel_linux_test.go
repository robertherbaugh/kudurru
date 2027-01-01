package clientlink

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func rawNeighbor(state uint16, flags byte, dst, mac []byte, confirmed, updated uint32) []byte {
	b := make([]byte, unix.SizeofNdMsg)
	binary.NativeEndian.PutUint16(b[8:], state)
	b[10] = flags
	attr := func(kind uint16, v []byte) {
		h := make([]byte, 4)
		binary.NativeEndian.PutUint16(h, uint16(4+len(v))) //nolint:gosec // G115: at most 16 bytes of test data
		binary.NativeEndian.PutUint16(h[2:], kind)
		b = append(append(b, h...), v...)
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	attr(unix.NDA_DST, dst)
	attr(unix.NDA_LLADDR, mac)
	ci := make([]byte, 16)
	binary.NativeEndian.PutUint32(ci, confirmed)
	binary.NativeEndian.PutUint32(ci[8:], updated)
	attr(unix.NDA_CACHEINFO, ci)
	return b
}

func TestParseNeighbor(t *testing.T) {
	v4, v6 := net.IPv4(192, 0, 2, 5).To4(), net.ParseIP("fd00::5").To16()
	mac := []byte{2, 0, 0, 0, 0, 5}
	for _, dst := range [][]byte{v4, v6} {
		e, ok := parseNeighbor(rawNeighbor(unix.NUD_STALE, 0, dst, mac, 90000, 3000))
		if !ok || e.ip.String() != net.IP(dst).String() || e.mac != [6]byte(mac) || e.age != 30*time.Second {
			t.Errorf("%v: %+v %v", net.IP(dst), e, ok)
		}
	}
	good := rawNeighbor(unix.NUD_REACHABLE, 0, v6, mac, 0, 0)
	for name, b := range map[string][]byte{
		"empty":         nil,
		"incomplete":    rawNeighbor(unix.NUD_INCOMPLETE, 0, v6, mac, 0, 0),
		"failed":        rawNeighbor(unix.NUD_FAILED, 0, v6, mac, 0, 0),
		"noarp":         rawNeighbor(unix.NUD_NOARP, 0, v6, mac, 0, 0),
		"proxy":         rawNeighbor(unix.NUD_PERMANENT, unix.NTF_PROXY, v6, mac, 0, 0),
		"no MAC":        rawNeighbor(unix.NUD_PERMANENT, 0, v6, nil, 0, 0),
		"zero MAC":      rawNeighbor(unix.NUD_PERMANENT, 0, v6, make([]byte, 6), 0, 0),
		"multicast MAC": rawNeighbor(unix.NUD_PERMANENT, 0, v6, []byte{1, 0, 0, 0, 0, 5}, 0, 0),
		"tunnel":        rawNeighbor(unix.NUD_PERMANENT, 0, v6, []byte{10, 0, 0, 1}, 0, 0),
		"multicast":     rawNeighbor(unix.NUD_PERMANENT, 0, net.ParseIP("ff02::1"), mac, 0, 0),
		"cut off":       good[:unix.SizeofNdMsg+10],
		"bad length":    append(append([]byte(nil), good[:unix.SizeofNdMsg]...), 0, 0, 0, 0),
	} {
		if e, ok := parseNeighbor(b); ok {
			t.Errorf("%s accepted: %+v", name, e)
		}
	}
}

// The dump needs no privilege and no neighbor to be there.
func TestReadNeighbors(t *testing.T) {
	if _, err := readNeighbors(); err != nil {
		t.Fatal(err)
	}
}

func TestConnected(t *testing.T) {
	const routes = `fd000000000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001     eth0
fd000000000000000000000000000001 80 00000000000000000000000000000000 00 00000000000000000000000000000000 00000000 00000002 00000000 80200001     eth0
fd000000000000010000000000000000 40 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003     eth0
fd000000000000020000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001      wg0
fd000000000000000000000000010000 70 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003     eth0
00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003     eth0
`
	links := map[string]bool{"eth0": true}
	n := newNetworks(links, nil, parseRoutes([]byte(routes), links))
	if len(n.list) != 3 {
		t.Errorf("kept %d routes, want the network and the two inside it: %v", len(n.list), n.list)
	}
	for addr, want := range map[string]bool{
		"fd00::5":       true,
		"fd00::1":       false, // this host
		"fd00::1:5":     false, // a part of the network is behind a gateway
		"fd00:0:0:1::5": false, // through a gateway
		"fd00:0:0:2::5": false, // a tunnel
		"2001:db8::1":   false, // the default route
	} {
		if got := n.contains(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

// probe and readNetworks on the real system: no privilege, no panic, no answer.
func TestProbeLoopback(t *testing.T) {
	addrs := []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1")}
	probe(addrs)
	onLink := readNetworks().contains
	for _, a := range append(addrs, netip.MustParseAddr("fe80::1"), netip.MustParseAddr("fe80::1%none")) {
		if onLink(a) {
			t.Errorf("%s is on a link", a)
		}
	}
}
