package clientlink

import (
	"net/netip"
	"sync"
	"time"
)

// network is a prefix of the interfaces or of the IPv6 routes of this host.
type network struct {
	prefix netip.Prefix
	// direct networks have no gateway and a link with MAC addresses, so that a
	// neighbor request can find a device there.
	direct bool
}

// networks is immutable.
type networks struct {
	zones map[string]bool // names and indexes of the links with MAC addresses
	own   map[netip.Addr]bool
	list  []network
}

// newNetworks keeps the direct networks, and of the others only those inside
// a direct one: a router can have a very large route table.
func newNetworks(zones map[string]bool, own map[netip.Addr]bool, all []network) *networks {
	out := &networks{zones: zones, own: own}
	for _, n := range all {
		if n.direct {
			out.list = append(out.list, n)
		}
	}
	direct := out.list
	for _, n := range all {
		if n.direct {
			continue
		}
		for _, d := range direct {
			if n.prefix.Bits() > d.prefix.Bits() && d.prefix.Contains(n.prefix.Addr()) {
				out.list = append(out.list, n)
				break
			}
		}
	}
	return out
}

// contains reports whether the most specific network of addr is direct.
func (n *networks) contains(addr netip.Addr) bool {
	if addr.Is6() && addr.IsLinkLocalUnicast() {
		return n.zones[addr.Zone()]
	}
	addr = addr.WithZone("")
	if n.own[addr] {
		return false
	}
	best, direct := -1, false
	for _, c := range n.list {
		if c.prefix.Bits() > best && c.prefix.Contains(addr) {
			best, direct = c.prefix.Bits(), c.direct
		}
	}
	return direct
}

// networkCache reads the networks again when they are older than
// pollInterval, because a query of an unknown device asks for them.
type networkCache struct {
	read func() *networks
	now  func() time.Time

	mu      sync.Mutex
	at      time.Time
	current *networks
}

func (c *networkCache) contains(addr netip.Addr) bool {
	c.mu.Lock()
	if now := c.now(); c.current == nil || now.Sub(c.at) >= pollInterval {
		c.current, c.at = c.read(), now
	}
	current := c.current
	c.mu.Unlock()
	return current.contains(addr)
}
