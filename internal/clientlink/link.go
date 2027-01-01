// Package clientlink finds the IPv4 addresses of the device behind an IPv6
// client address, so that the device keeps its client group on IPv6 (D467).
//
// A device has one MAC address on a network for both families. The MAC of an
// IPv6 address comes from the client inventory or from the neighbor table of
// this host; the IPv4 addresses of that MAC come from the inventory, from the
// DHCP leases of this node and from the neighbor table. Nothing here
// authenticates a client: a host that can forge its MAC address can also forge
// its IPv4 address.
package clientlink

import (
	"net/netip"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/internal/inventory"
)

// maxIPv4 bounds the addresses of one MAC. A MAC with more is a router with
// proxy ARP or a repeater, not one device.
const maxIPv4 = 8

// NeighborSource is the neighbor table of this host (Neighbors).
type NeighborSource interface {
	// Lookup returns the MAC address of an IPv6 address and the IPv4 addresses
	// the same MAC uses now; "" when the address is unknown.
	Lookup(addr netip.Addr, at time.Time) (mac string, ipv4 []netip.Addr)
	// IPv4s returns the IPv4 addresses mac uses now.
	IPv4s(mac string, at time.Time) []netip.Addr
	// Resolve asks the connected networks which of candidates mac uses.
	Resolve(mac string, candidates []netip.Addr, at time.Time) []netip.Addr
}

// LeaseSource returns the addresses of the live DHCP leases of a MAC on this
// node (dhcpdns.Resolver).
type LeaseSource interface {
	LeaseAddresses(mac string, at time.Time) []netip.Addr
}

// Link is what is known about the device behind an IPv6 address.
type Link struct {
	// MAC is the address of the device in the neighbor table; "" when the
	// inventory identified the IPv6 address itself or when it is unknown.
	MAC string
	// IPv4 are the addresses of the device, sorted.
	IPv4 []netip.Addr
	// Many reports that the MAC has too many addresses for one device; IPv4 is
	// empty then.
	Many bool
}

// Linker joins the sources. A nil *Linker links nothing.
type Linker struct {
	Neighbors NeighborSource
	Leases    LeaseSource
}

// Link finds the device behind addr. Only IPv6 addresses are linked.
func (l *Linker) Link(addr netip.Addr, snapshot *inventory.Snapshot, at time.Time) Link {
	if l == nil || !addr.IsValid() {
		return Link{}
	}
	zoned := addr
	addr = addr.Unmap().WithZone("")
	if !addr.Is6() || addr.IsLoopback() || addr.IsUnspecified() {
		return Link{}
	}
	var out Link
	add := func(addrs []netip.Addr) {
		for _, a := range addrs {
			if a.Is4() && !slices.Contains(out.IPv4, a) {
				out.IPv4 = append(out.IPv4, a)
			}
		}
	}
	var macs []string
	if c := snapshot.Lookup(addr, at); c != nil {
		// The inventory knows this address: its device is the identity.
		for _, a := range c.IPs {
			if snapshot.Lookup(a, at) == c {
				add([]netip.Addr{a})
			}
		}
		macs = c.MACs
		if l.Neighbors != nil {
			for _, mac := range macs {
				add(l.Neighbors.IPv4s(mac, at))
			}
		}
	} else if l.Neighbors != nil {
		mac, ipv4 := l.Neighbors.Lookup(zoned, at)
		if mac == "" {
			return Link{}
		}
		out.MAC, macs = mac, []string{mac}
		add(ipv4)
	}
	for _, mac := range macs {
		add(snapshot.IPv4s(mac, at))
		if l.Leases != nil {
			add(l.Leases.LeaseAddresses(mac, at))
		}
	}
	if len(out.IPv4) > maxIPv4 {
		out.IPv4, out.Many = nil, true
	}
	slices.SortFunc(out.IPv4, netip.Addr.Compare)
	return out
}

// Resolve completes a link that has a MAC but no IPv4 address: the device has
// used only IPv6 with this host. candidates are the addresses that matter.
func (l *Linker) Resolve(link Link, candidates []netip.Addr, at time.Time) Link {
	if l != nil && l.Neighbors != nil && link.MAC != "" && !link.Many && len(link.IPv4) == 0 && len(candidates) > 0 {
		link.IPv4 = l.Neighbors.Resolve(link.MAC, candidates, at)
	}
	return link
}
