package oswin

import (
	"net/netip"
	"slices"
)

// socket is an open UDP socket or a listening TCP socket and the process that has it.
type socket struct {
	At  netip.AddrPort
	PID uint32
}

// holders are the processes that have port 53 of an address of the stub, or of all
// addresses, without this one itself.
func holders(sockets []socket, at []netip.Addr, self uint32) []uint32 {
	var out []uint32
	for _, s := range sockets {
		addr := s.At.Addr().Unmap()
		if s.At.Port() == 53 && s.PID != self && (addr == netip.IPv4Unspecified() || slices.Contains(at, addr)) && !slices.Contains(out, s.PID) {
			out = append(out, s.PID)
		}
	}
	return out
}
