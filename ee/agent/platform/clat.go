package platform

import "net/netip"

// clat is where the translator of 464XLAT (RFC 6877) puts IPv4 on a network without it,
// as macOS does on a phone's hotspot: RFC 7335.
var clat = netip.MustParsePrefix("192.0.0.0/29")

// CLAT reports whether a gateway is that of such a translator. It has the same address
// on every IPv6-only network, so it tells none apart; the IPv6 router does.
func CLAT(gateway netip.Addr) bool { return clat.Contains(gateway.Unmap()) }
