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

// readNetworks returns the networks of the interfaces with MAC addresses. A
// host with a /128 address has its IPv6 network in the routes only.
func readNetworks() *networks {
	zones, own, all := map[string]bool{}, map[netip.Addr]bool{}, []network(nil)
	links, err := net.Interfaces()
	if err != nil {
		return newNetworks(nil, nil, nil)
	}
	for _, link := range links {
		if !hasMACs(link) {
			continue
		}
		zones[link.Name], zones[strconv.Itoa(link.Index)] = true, true
		addrs, err := link.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				own[p.Addr()] = true
				all = append(all, network{prefix: p.Masked(), direct: true})
			}
		}
	}
	if routes, err := os.ReadFile("/proc/net/ipv6_route"); err == nil {
		all = append(all, parseRoutes(routes, zones)...)
	}
	return newNetworks(zones, own, all)
}

func hasMACs(link net.Interface) bool {
	return len(link.HardwareAddr) == 6 && link.Flags&net.FlagUp != 0 && link.Flags&(net.FlagLoopback|net.FlagPointToPoint) == 0
}

// parseRoutes reads the format of /proc/net/ipv6_route. links has the names of
// the links with MAC addresses.
func parseRoutes(routes []byte, links map[string]bool) []network {
	var out []network
	for lines := bufio.NewScanner(bytes.NewReader(routes)); lines.Scan(); {
		f := strings.Fields(lines.Text())
		if len(f) != 10 {
			continue
		}
		raw, err := hex.DecodeString(f[0])
		bits, err2 := strconv.ParseUint(f[1], 16, 8)
		flags, err3 := strconv.ParseUint(f[8], 16, 32)
		dst, ok := netip.AddrFromSlice(raw)
		if err != nil || err2 != nil || err3 != nil || !ok || flags&unix.RTF_UP == 0 {
			continue
		}
		p, err := dst.Prefix(int(bits))
		if err != nil {
			continue
		}
		out = append(out, network{prefix: p, direct: bits > 0 && links[f[9]] && flags&(unix.RTF_GATEWAY|unix.RTF_REJECT|unix.RTF_LOCAL) == 0})
	}
	return out
}
