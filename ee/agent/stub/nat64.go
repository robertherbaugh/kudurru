package stub

import (
	"net/netip"
	"slices"

	"github.com/miekg/dns"
)

// NAT64Name is the name whose AAAA answer shows the prefix of a network that has IPv6
// only (RFC 7050). The owner's server cannot know that prefix, so the agent makes the
// IPv6 addresses itself (dev-docs/device-agent.md 11.4).
const NAT64Name = "ipv4only.arpa."

// nat64Known are the IPv4 addresses that NAT64Name has everywhere.
var nat64Known = []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 0, 170}), netip.AddrFrom4([4]byte{192, 0, 0, 171})}

// nat64Lengths are the prefix lengths of RFC 6052, the usual one first.
var nat64Lengths = []int{96, 64, 56, 48, 40, 32}

// NAT64Prefix finds the prefix in the AAAA answer for NAT64Name. ok is false when the
// network does not translate.
func NAT64Prefix(m *dns.Msg) (prefix netip.Prefix, ok bool) {
	for _, rr := range m.Answer {
		aaaa, isAAAA := rr.(*dns.AAAA)
		if !isAAAA {
			continue
		}
		addr, valid := netip.AddrFromSlice(aaaa.AAAA.To16())
		if !valid || addr.Is4In6() {
			continue
		}
		for _, bits := range nat64Lengths {
			if v4, ok := extract(addr, bits); ok && slices.Contains(nat64Known, v4) {
				return netip.PrefixFrom(addr, bits).Masked(), true
			}
		}
	}
	return netip.Prefix{}, false
}

// extract reads the IPv4 address behind a prefix; bits 64 to 71 are always zero.
func extract(addr netip.Addr, bits int) (netip.Addr, bool) {
	b := addr.As16()
	if bits != 96 && b[8] != 0 {
		return netip.Addr{}, false
	}
	var v4 [4]byte
	at := bits / 8
	for i := range v4 {
		if at == 8 && bits != 96 {
			at++
		}
		v4[i] = b[at]
		at++
	}
	return netip.AddrFrom4(v4), true
}

// Embed returns the IPv6 address under which the network translates an IPv4 address.
func Embed(prefix netip.Prefix, v4 netip.Addr) netip.Addr {
	b, from := prefix.Addr().As16(), v4.Unmap().As4()
	at := prefix.Bits() / 8
	for _, x := range from {
		if at == 8 && prefix.Bits() != 96 {
			b[at] = 0
			at++
		}
		b[at] = x
		at++
	}
	return netip.AddrFrom16(b)
}

// synthesize makes an AAAA answer of an A answer. It returns nil when there is nothing
// to translate: no address, or only 0.0.0.0, which is how a blocked name looks.
func synthesize(prefix netip.Prefix, aaaa, a *dns.Msg) *dns.Msg {
	out := aaaa.Copy()
	out.Answer, out.Ns = nil, nil
	found := false
	for _, rr := range a.Answer {
		v4, ok := rr.(*dns.A)
		if !ok {
			out.Answer = append(out.Answer, dns.Copy(rr)) // the CNAME chain
			continue
		}
		addr, valid := netip.AddrFromSlice(v4.A.To4())
		if !valid || addr.IsUnspecified() || addr.IsLoopback() {
			continue
		}
		h := v4.Hdr
		h.Rrtype, h.Rdlength = dns.TypeAAAA, 0
		v6 := Embed(prefix, addr).As16()
		out.Answer = append(out.Answer, &dns.AAAA{Hdr: h, AAAA: v6[:]})
		found = true
	}
	if !found {
		return nil
	}
	return out
}
