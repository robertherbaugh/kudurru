package oslinux

import (
	"encoding/binary"
	"net/netip"
	"reflect"
	"testing"
)

// attr and message build what the kernel sends.
func attr(kind uint16, value []byte) []byte {
	b := binary.NativeEndian.AppendUint16(nil, uint16(4+len(value))) //nolint:gosec // G115: small
	b = binary.NativeEndian.AppendUint16(b, kind)
	b = append(b, value...)
	return append(b, make([]byte, align(len(value))-len(value))...)
}

func u32(n int) []byte { return binary.NativeEndian.AppendUint32(nil, uint32(n)) } //nolint:gosec // G115: small

func message(kind uint16, header []byte, attributes ...[]byte) []byte {
	body := header
	for _, a := range attributes {
		body = append(body, a...)
	}
	b := u32(16 + len(body))
	b = binary.NativeEndian.AppendUint16(b, kind)
	b = append(b, make([]byte, 10)...)
	b = append(b, body...)
	return append(b, make([]byte, align(len(b))-len(b))...)
}

func linkHeader(hardware uint16, index int, flags int) []byte {
	b := binary.NativeEndian.AppendUint16([]byte{0, 0}, hardware)
	b = append(append(b, u32(index)...), u32(flags)...)
	return append(b, 0, 0, 0, 0)
}

func state(b []byte) kernelState {
	var k kernelState
	for _, m := range messages(b) {
		k.add(m)
	}
	return k
}

func TestKernelMessages(t *testing.T) {
	a4 := func(s string) []byte { a := netip.MustParseAddr(s); return a.AsSlice() }
	var b []byte
	b = append(b, message(rtmNewLink, linkHeader(1, 2, flagUp), attr(iflaIfname, []byte("eth0\x00")))...)
	b = append(b, message(rtmNewLink, linkHeader(0xfffe, 3, flagUp), attr(iflaIfname, []byte("wg0\x00")), attr(iflaMaster, u32(9)), attr(iflaLinkInfo|0x8000, attr(iflaInfoKind, []byte("wireguard\x00"))))...)
	b = append(b, message(rtmNewAddr, append([]byte{familyIPv4, 24, 0, 0}, u32(2)...), attr(ifaAddress, a4("192.168.1.5")))...)
	b = append(b, message(rtmNewAddr, append([]byte{familyIPv6, 64, 0, 0}, u32(3)...), attr(ifaAddress, a4("fe80::1")))...)
	b = append(b, message(rtmNewRoute, []byte{familyIPv4, 0, 0, 0, tableMain, 0, 0, unicast, 0, 0, 0, 0}, attr(rtaOif, u32(2)), attr(rtaGateway, a4("192.168.1.1")), attr(rtaPriority, u32(600)))...)
	b = append(b, message(rtmNewRoute, []byte{familyIPv6, 0, 0, 0, 252, 0, 0, unicast, 0, 0, 0, 0}, attr(rtaOif, u32(3)), attr(rtaTable, u32(51820)))...)
	b = append(b, message(rtmNewRoute, []byte{familyIPv4, 32, 0, 0, tableMain, 0, 0, 2 /* local */, 0, 0, 0, 0}, attr(rtaOif, u32(1)))...)
	b = append(b, message(rtmNewNeigh, append(append([]byte{familyIPv4, 0, 0, 0}, u32(2)...), 0, 0, 0, 0), attr(ndaDst, a4("192.168.1.1")), attr(ndaLLAddr, []byte(macForTests)))...)
	b = append(b, message(rtmNewNeigh, append(append([]byte{familyIPv4, 0, 0, 0}, u32(2)...), 0, 0, 0, 0), attr(ndaDst, a4("192.168.1.7")), attr(ndaLLAddr, make([]byte, 6)))...)
	b = append(b, message(nlmsgDone, nil)...)
	b = append(b, message(rtmNewLink, linkHeader(1, 8, 0), attr(iflaIfname, []byte("after\x00")))...)

	want := kernelState{
		links:     []kernelLink{{index: 2, name: "eth0", hardware: 1, flags: flagUp}, {index: 3, master: 9, name: "wg0", kind: "wireguard", hardware: 0xfffe, flags: flagUp}},
		addressed: map[int]bool{2: true},
		routes: []route{
			{dst: netip.MustParsePrefix("0.0.0.0/0"), gateway: netip.MustParseAddr("192.168.1.1"), oif: 2, metric: 600, table: tableMain},
			{dst: netip.MustParsePrefix("::/0"), oif: 3, table: 51820},
		},
		neighbors: []neighbor{{oif: 2, addr: netip.MustParseAddr("192.168.1.1"), mac: macForTests}},
	}
	if got := state(b); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	for i := range b { // half a message is no message, and never a crash
		state(b[:i])
	}
}

const macForTests = "\x02\x00\x00\x00\x00\x01"

func TestHop(t *testing.T) {
	k := kernelState{routes: []route{through(2, 100, "0.0.0.0/0", "10.0.0.1"), through(3, 50, "0.0.0.0/0", "10.1.0.1"), through(4, 900, "10.9.0.0/16", ""), {dst: netip.MustParsePrefix("10.9.9.0/24"), oif: 5, table: 100}}}
	for to, want := range map[string]int{"8.8.8.8": 3, "10.9.9.1": 4, "10.9.1.1": 4} {
		if r, ok := k.hop(netip.MustParseAddr(to), func(int) bool { return false }); !ok || r.oif != want {
			t.Errorf("%s leaves over %d, %v", to, r.oif, ok)
		}
	}
	if r, _ := k.hop(netip.MustParseAddr("8.8.8.8"), func(i int) bool { return i == 3 }); r.oif != 2 {
		t.Errorf("leaves over %d", r.oif)
	}
	if _, ok := k.hop(netip.MustParseAddr("2001:db8::1"), func(int) bool { return false }); ok {
		t.Error("a route for IPv6")
	}
}

func FuzzKernelMessages(f *testing.F) {
	f.Add(message(rtmNewLink, linkHeader(1, 2, flagUp), attr(iflaIfname, []byte("eth0\x00"))))
	f.Add(message(rtmNewRoute, []byte{familyIPv4, 0, 0, 0, tableMain, 0, 0, unicast, 0, 0, 0, 0}, attr(rtaOif, u32(2))))
	f.Fuzz(func(_ *testing.T, b []byte) {
		facts := facts{kernel: state(b)}
		facts.network()
	})
}
