package clientlink

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// The states in which the kernel knows the MAC address. An entry without
	// one (INCOMPLETE, FAILED) or without resolution (NOARP) is not used.
	knownStates = unix.NUD_REACHABLE | unix.NUD_STALE | unix.NUD_DELAY | unix.NUD_PROBE | unix.NUD_PERMANENT
	// clockTick is the unit of the times in nda_cacheinfo (USER_HZ is 100).
	clockTick = 10 * time.Millisecond
)

// readNeighbors dumps the IPv6 and ARP tables. It needs no privilege.
func readNeighbors() ([]neighbor, error) {
	raw, err := syscall.NetlinkRIB(unix.RTM_GETNEIGH, unix.AF_UNSPEC)
	if err != nil {
		return nil, fmt.Errorf("neighbor table: %w", err)
	}
	messages, err := syscall.ParseNetlinkMessage(raw)
	if err != nil {
		return nil, fmt.Errorf("neighbor table: %w", err)
	}
	var out []neighbor
	for _, m := range messages {
		if m.Header.Type != unix.RTM_NEWNEIGH {
			continue
		}
		if e, ok := parseNeighbor(m.Data); ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// parseNeighbor reads a struct ndmsg with its attributes.
func parseNeighbor(b []byte) (neighbor, bool) {
	if len(b) < unix.SizeofNdMsg {
		return neighbor{}, false
	}
	state, flags := binary.NativeEndian.Uint16(b[8:]), b[10]
	if state&knownStates == 0 || flags&unix.NTF_PROXY != 0 {
		return neighbor{}, false
	}
	var ip netip.Addr
	var mac []byte
	var age time.Duration
	for b = b[unix.SizeofNdMsg:]; len(b) >= unix.SizeofRtAttr; {
		size := int(binary.NativeEndian.Uint16(b))
		if size < unix.SizeofRtAttr || size > len(b) {
			return neighbor{}, false
		}
		value := b[unix.SizeofRtAttr:size]
		switch binary.NativeEndian.Uint16(b[2:]) {
		case unix.NDA_DST:
			ip, _ = netip.AddrFromSlice(value)
		case unix.NDA_LLADDR:
			mac = value
		case unix.NDA_CACHEINFO:
			if len(value) >= 12 {
				// confirmed, used, updated: ticks since each of them.
				age = time.Duration(min(binary.NativeEndian.Uint32(value), binary.NativeEndian.Uint32(value[8:]))) * clockTick
			}
		}
		b = b[min((size+unix.RTA_ALIGNTO-1)&^(unix.RTA_ALIGNTO-1), len(b)):]
	}
	if !usable(ip, mac) {
		return neighbor{}, false
	}
	return neighbor{ip: ip, mac: [6]byte(mac), age: age}, true
}

// onLink reports whether addr is on a directly connected network whose
// interface has MAC addresses, so that a neighbor request can find it.
func onLink(addr netip.Addr) bool {
	if addr.Is6() && addr.IsLinkLocalUnicast() {
		link, err := net.InterfaceByName(addr.Zone())
		if index, e := strconv.Atoi(addr.Zone()); e == nil {
			link, err = net.InterfaceByIndex(index)
		}
		return err == nil && hasMACs(*link)
	}
	links, err := net.Interfaces()
	if err != nil {
		return false
	}
	usable := map[string]bool{}
	for _, link := range links {
		if !hasMACs(link) {
			continue
		}
		usable[link.Name] = true
		addrs, err := link.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Masked().Contains(addr) {
				return p.Addr() != addr
			}
		}
	}
	if !addr.Is6() {
		return false
	}
	// A host with a /128 address has the network in its routes only.
	routes, err := os.ReadFile("/proc/net/ipv6_route")
	return err == nil && connected(routes, usable, addr)
}

func hasMACs(link net.Interface) bool {
	return len(link.HardwareAddr) == 6 && link.Flags&net.FlagUp != 0 && link.Flags&(net.FlagLoopback|net.FlagPointToPoint) == 0
}

// connected reports whether the most specific route of /proc/net/ipv6_route
// for addr has no gateway and uses one of links.
func connected(routes []byte, links map[string]bool, addr netip.Addr) bool {
	best, direct := -1, false
	for lines := bufio.NewScanner(bytes.NewReader(routes)); lines.Scan(); {
		f := strings.Fields(lines.Text())
		if len(f) != 10 {
			continue
		}
		raw, err := hex.DecodeString(f[0])
		bits, err2 := strconv.ParseUint(f[1], 16, 8)
		flags, err3 := strconv.ParseUint(f[8], 16, 32)
		dst, ok := netip.AddrFromSlice(raw)
		if err != nil || err2 != nil || err3 != nil || !ok || int(bits) <= best || flags&unix.RTF_UP == 0 {
			continue
		}
		if p, err := dst.Prefix(int(bits)); err != nil || !p.Contains(addr) {
			continue
		}
		best = int(bits)
		direct = bits > 0 && links[f[9]] && flags&(unix.RTF_GATEWAY|unix.RTF_REJECT|unix.RTF_LOCAL) == 0
	}
	return direct
}
