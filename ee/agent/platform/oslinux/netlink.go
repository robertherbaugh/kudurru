package oslinux

import (
	"encoding/binary"
	"net/netip"
	"strings"
)

// The answers of the kernel's routing socket, read without any library: links, addresses,
// routes and neighbors. Numbers are those of linux/rtnetlink.h and its companions; the
// parser is ordinary code, so it is tested everywhere. A message that is too short or
// malformed is skipped.

const (
	rtmNewLink  = 16
	rtmNewAddr  = 20
	rtmNewRoute = 24
	rtmNewNeigh = 28
	nlmsgDone   = 3
	nlmsgError  = 2

	iflaIfname   = 3
	iflaMaster   = 10
	iflaLinkInfo = 18
	iflaInfoKind = 1

	ifaAddress = 1
	ifaLocal   = 2

	rtaDst      = 1
	rtaOif      = 4
	rtaGateway  = 5
	rtaPriority = 6
	rtaTable    = 15

	ndaDst    = 1
	ndaLLAddr = 2

	flagUp       = 0x1
	flagLoopback = 0x8

	arpPPP      = 512
	arpLoopback = 772

	tableMain = 254
	unicast   = 1

	familyIPv4 = 2
	familyIPv6 = 10
)

type nlMessage struct {
	kind uint16
	body []byte
}

// messages splits what the socket returned.
func messages(b []byte) []nlMessage {
	var out []nlMessage
	for len(b) >= 16 {
		n := int(binary.NativeEndian.Uint32(b))
		if n < 16 || n > len(b) {
			break
		}
		kind := binary.NativeEndian.Uint16(b[4:])
		if kind == nlmsgDone || kind == nlmsgError {
			break
		}
		out = append(out, nlMessage{kind, b[16:n]})
		b = b[min(align(n), len(b)):]
	}
	return out
}

func align(n int) int { return (n + 3) &^ 3 }

// attributes calls f with each attribute after a header of the given length.
func attributes(b []byte, header int, f func(kind uint16, value []byte)) {
	if len(b) < header {
		return
	}
	for b = b[header:]; len(b) >= 4; {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 4 || n > len(b) {
			return
		}
		f(binary.NativeEndian.Uint16(b[2:])&0x3fff, b[4:n]) // without the flags "nested" and "network order"
		b = b[min(align(n), len(b)):]
	}
}

func number(b []byte) int {
	if len(b) < 4 {
		return 0
	}
	return int(binary.NativeEndian.Uint32(b))
}

func cString(b []byte) string { s, _, _ := strings.Cut(string(b), "\x00"); return s }

// address reads 4 or 16 bytes.
func address(b []byte) netip.Addr {
	a, _ := netip.AddrFromSlice(b)
	return a.Unmap()
}

// kernelLink is a network interface as the kernel sees it.
type kernelLink struct {
	index, master int
	name, kind    string // kind is empty for hardware
	hardware      uint16 // ARPHRD_*
	flags         uint32
}

// route is a unicast route.
type route struct {
	dst     netip.Prefix
	gateway netip.Addr
	oif     int
	metric  int
	table   int
}

// neighbor is a machine on the local network.
type neighbor struct {
	oif  int
	addr netip.Addr
	mac  string
}

// kernelState is everything that the kernel says about the network.
type kernelState struct {
	links     []kernelLink
	addressed map[int]bool // links with an address that is not only for the link itself
	routes    []route
	neighbors []neighbor
}

func (k *kernelState) add(m nlMessage) {
	b := m.body
	switch m.kind {
	case rtmNewLink: // family, pad, type, index, flags, change
		if len(b) < 16 {
			return
		}
		l := kernelLink{hardware: binary.NativeEndian.Uint16(b[2:]), index: number(b[4:]), flags: binary.NativeEndian.Uint32(b[8:])}
		attributes(b, 16, func(kind uint16, v []byte) {
			switch kind {
			case iflaIfname:
				l.name = cString(v)
			case iflaMaster:
				l.master = number(v)
			case iflaLinkInfo:
				attributes(v, 0, func(kind uint16, v []byte) {
					if kind == iflaInfoKind {
						l.kind = cString(v)
					}
				})
			}
		})
		if l.index > 0 && l.name != "" {
			k.links = append(k.links, l)
		}
	case rtmNewAddr: // family, prefix length, flags, scope, index
		if len(b) < 8 {
			return
		}
		attributes(b, 8, func(kind uint16, v []byte) {
			if a := address(v); (kind == ifaAddress || kind == ifaLocal) && a.IsValid() && !a.IsLinkLocalUnicast() && !a.IsLoopback() {
				if k.addressed == nil {
					k.addressed = map[int]bool{}
				}
				k.addressed[number(b[4:])] = true
			}
		})
	case rtmNewRoute: // family, dst length, src length, tos, table, protocol, scope, type, flags
		if len(b) < 12 || b[7] != unicast || b[0] != familyIPv4 && b[0] != familyIPv6 {
			return
		}
		r, bits := route{table: int(b[4])}, int(b[1])
		dst := netip.IPv4Unspecified()
		if b[0] == familyIPv6 {
			dst = netip.IPv6Unspecified()
		}
		attributes(b, 12, func(kind uint16, v []byte) {
			switch kind {
			case rtaDst:
				if a, ok := netip.AddrFromSlice(v); ok && a.Is4() == dst.Is4() {
					dst = a
				}
			case rtaOif:
				r.oif = number(v)
			case rtaGateway:
				r.gateway = address(v)
			case rtaPriority:
				r.metric = number(v)
			case rtaTable:
				r.table = number(v)
			}
		})
		if r.dst = netip.PrefixFrom(dst, bits); r.dst.IsValid() && r.oif > 0 {
			k.routes = append(k.routes, r)
		}
	case rtmNewNeigh: // family, pad, pad, index, state, flags, type
		if len(b) < 12 {
			return
		}
		n := neighbor{oif: number(b[4:])}
		attributes(b, 12, func(kind uint16, v []byte) {
			switch kind {
			case ndaDst:
				n.addr = address(v)
			case ndaLLAddr:
				if len(v) <= 32 {
					n.mac = string(v)
				}
			}
		})
		if n.addr.IsValid() && strings.Trim(n.mac, "\x00") != "" {
			k.neighbors = append(k.neighbors, n)
		}
	}
}

// hop finds the route of an address in the main table: the longest prefix, then the
// smallest metric. A link with skip set does not count.
func (k *kernelState) hop(to netip.Addr, skip func(index int) bool) (route, bool) {
	best, found := route{}, false
	for _, r := range k.routes {
		if r.table != tableMain || !r.dst.Contains(to.WithZone("")) || skip(r.oif) {
			continue
		}
		if !found || r.dst.Bits() > best.dst.Bits() || r.dst.Bits() == best.dst.Bits() && r.metric < best.metric {
			best, found = r, true
		}
	}
	return best, found
}

// defaults are the default routes of the main table, the preferred one first.
func (k *kernelState) defaults(skip func(index int) bool) []route {
	var out []route
	for _, r := range k.routes {
		if r.table == tableMain && r.dst.Bits() == 0 && !skip(r.oif) {
			i := len(out)
			for i > 0 && before(r, out[i-1]) {
				i--
			}
			out = append(out[:i], append([]route{r}, out[i:]...)...)
		}
	}
	return out
}

// before prefers a smaller metric, then IPv4, whose gateway tells networks apart better,
// then the lower index, so that the order never depends on the kernel.
func before(a, b route) bool {
	switch {
	case a.metric != b.metric:
		return a.metric < b.metric
	case a.dst.Addr().Is4() != b.dst.Addr().Is4():
		return a.dst.Addr().Is4()
	default:
		return a.oif < b.oif
	}
}
