package stub

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

func link(index uint8, kind platform.LinkKind, isDefault bool, suffixes ...string) platform.Link {
	return platform.Link{
		Index: int(index), Name: []string{"", "eth0", "tun0", "tun1", "docker0"}[index], Kind: kind, Default: isDefault,
		Resolvers: []netip.AddrPort{netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 2, index}), 53)}, Suffixes: suffixes,
	}
}

// TestRoute is the table of 11.4 for the four ways a name can be decided: with the server
// in use and without it, in an open and in a closed group.
func TestRoute(t *testing.T) {
	hotel := link(1, platform.LinkPhysical, true, "corp.example", "com", "lan", "")
	office := link(2, platform.LinkVPN, false, "corp.example", "ad.corp.example")
	second := link(3, platform.LinkVPN, false, "branch.example", "")
	container := link(4, platform.LinkVirtual, false, "docker.internal")
	plan := func(f func(*Plan)) *Plan {
		p := &Plan{Mode: ToServer, Links: []platform.Link{hotel, office, second, container}, Internal: []string{"corp.example", "intra.example"}}
		if f != nil {
			f(p)
		}
		return p
	}
	noVPN := func(p *Plan) { p.Links = []platform.Link{hotel, container} }
	const other = "www.example.org."
	for _, c := range []struct {
		name string
		plan *Plan
		ask  string
		kind Kind
		link int
	}{
		// Rule 1.
		{"probe", plan(nil), "0123.probe.kudurru-agent.internal.", KindLocal, 0},
		{"probe in any case and state", plan(func(p *Plan) { p.Mode = ToStale }), "0123.PROBE.Kudurru-Agent.INTERNAL", KindLocal, 0},
		{"probe look-alike", plan(nil), "xprobe.kudurru-agent.internal.", KindNetwork, 1},
		// Rule 2: the VPN before a hotel that announces the company's suffix.
		{"internal, the VPN lists it", plan(nil), "wiki.corp.example.", KindNetwork, 2},
		{"internal, any VPN", plan(nil), "wiki.intra.example.", KindNetwork, 2},
		{"internal, no VPN", plan(noVPN), "wiki.corp.example.", KindNetwork, 1},
		{"internal, nobody lists it", plan(noVPN), "wiki.intra.example.", KindNetwork, 1},
		{"internal, closed and without the server", plan(func(p *Plan) { noVPN(p); p.Closed, p.Mode = true, ToStale }), "wiki.corp.example.", KindNetwork, 1},
		{"internal, no network at all", plan(func(p *Plan) { p.Links = nil }), "wiki.corp.example.", KindNone, 0},
		{"internal wpad over the VPN", plan(nil), "wpad.corp.example.", KindNetwork, 2},
		{"internal wpad without a VPN", plan(noVPN), "wpad.corp.example.", KindServer, 0},
		{"internal wpad, no VPN and no server", plan(func(p *Plan) { noVPN(p); p.Mode = ToNetwork }), "WPAD.corp.example.", KindNotThere, 0},
		// Rule 3: by whole labels, the longest suffix first; "" claims nothing.
		{"suffix of a VPN", plan(func(p *Plan) { p.Internal = nil }), "dc1.ad.corp.example.", KindNetwork, 2},
		{"suffix of the second VPN", plan(nil), "nas.branch.example.", KindNetwork, 3},
		{"suffix by whole labels", plan(func(p *Plan) { p.Internal = nil }), "evilcorp.example.", KindServer, 0},
		{"a VPN that claims every name", plan(nil), other, KindServer, 0},
		// Rule 4.
		{"wpad", plan(nil), "wpad.", KindServer, 0},
		{"wpad with a suffix of the network", plan(nil), "wpad.lan.", KindServer, 0},
		{"wpad while the server is away", plan(func(p *Plan) { p.Mode = ToNetwork }), "wpad.lan.", KindNotThere, 0},
		{"wpad while it waits", plan(func(p *Plan) { p.Mode = Hold }), "wpad", KindNotThere, 0},
		{"wpad below a label", plan(nil), "a.wpad.example.org.", KindServer, 0},
		// Rule 5.
		{"single label", plan(nil), "printer", KindNetwork, 1},
		{"lan", plan(nil), "nas.lan.", KindNetwork, 1},
		{"reverse private", plan(nil), "10.1.168.192.in-addr.arpa.", KindNetwork, 1},
		{"reverse public", plan(nil), "8.8.8.8.in-addr.arpa.", KindServer, 0},
		{"not a private name", plan(nil), "atlan.", KindNetwork, 1}, // one label is private
		{"not below lan", plan(nil), "nas.atlan.", KindServer, 0},
		{"private, server in the same network", plan(func(p *Plan) { p.LAN = true }), "nas.lan.", KindServer, 0},
		{"private, closed", plan(func(p *Plan) { p.Closed = true }), "nas.lan.", KindServer, 0},
		{"private, closed, server away", plan(func(p *Plan) { p.Closed, p.Mode = true, ToStale }), "nas.lan.", KindStale, 0},
		{"private, closed, paused", plan(func(p *Plan) { p.Closed, p.Mode = true, ToNetwork }), "nas.lan.", KindNetwork, 1},
		// Rule 6.
		{"time, the server is there", plan(nil), "time.windows.com.", KindServer, 0},
		{"time, the server is away", plan(func(p *Plan) { p.Closed, p.Mode = true, ToStale }), "2.debian.pool.ntp.org.", KindNetwork, 1},
		{"time, before the first race", plan(func(p *Plan) { p.Closed, p.Mode = true, Hold }), "time.apple.com.", KindNetwork, 1},
		{"no time server", plan(func(p *Plan) { p.Closed, p.Mode = true, ToStale }), "atime.apple.com.", KindStale, 0},
		// Rule 7, and a network that announces a public suffix as its own.
		{"server", plan(nil), other, KindServer, 0},
		{"hostile suffix", plan(nil), "www.bank.com.", KindServer, 0},
		{"network", plan(func(p *Plan) { p.Mode = ToNetwork }), other, KindNetwork, 1},
		{"waiting", plan(func(p *Plan) { p.Mode = Hold }), other, KindHold, 0},
		{"stale", plan(func(p *Plan) { p.Mode = ToStale }), other, KindStale, 0},
		{"the root", plan(nil), ".", KindServer, 0},
	} {
		if w := c.plan.Route(c.ask); w.Kind != c.kind || w.Link.Index != c.link {
			t.Errorf("%s: %s goes to %v, link %d; want %v, link %d", c.name, c.ask, w.Kind, w.Link.Index, c.kind, c.link)
		}
	}
	for _, name := range timeNames {
		if w := plan(func(p *Plan) { p.Closed, p.Mode = true, ToStale }).Route(dns.Fqdn(name)); w.Kind != KindNetwork {
			t.Errorf("%s: %v", name, w.Kind)
		}
	}
}

// TestDefaultLink: a VPN with the default route wins, and a container never carries the
// names of the machine.
func TestDefaultLink(t *testing.T) {
	wire, vpn, box := link(1, platform.LinkPhysical, true), link(2, platform.LinkVPN, true), link(4, platform.LinkVirtual, false)
	idle := wire
	idle.Default = false
	mute := vpn
	mute.Resolvers = nil
	for _, c := range []struct {
		links []platform.Link
		want  int
	}{{[]platform.Link{wire, vpn}, 2}, {[]platform.Link{mute, wire}, 1}, {[]platform.Link{box, idle}, 1}, {[]platform.Link{box}, 0}, {nil, 0}} {
		l, ok := (&Plan{Links: c.links}).DefaultLink()
		if l.Index != c.want || ok != (c.want != 0) {
			t.Errorf("%v: link %d", c.links, l.Index)
		}
	}
}

// TestKeepSuffix: only what the plan itself would send to the link stays there, and only
// when it is a DNS name (11.10, rule 5).
func TestKeepSuffix(t *testing.T) {
	evil := []string{"com", "", "example.org", "lan", "a b", "x;reboot", "$(id).lan", "../etc", "-dash.lan", "corp.example\nnameserver 6.6.6.6", "corp.example"}
	hotel := link(1, platform.LinkPhysical, true, evil...)
	vpn := link(2, platform.LinkVPN, false, "corp.example", "ad.example", "", "bad name", "x\x00y")
	for _, c := range []struct {
		name string
		plan Plan
		want []string
	}{
		{"hotel", Plan{Links: []platform.Link{hotel}}, []string{"lan"}},
		{"hotel in a closed group", Plan{Links: []platform.Link{hotel}, Closed: true}, []string{}},
		{"hotel and an internal domain", Plan{Links: []platform.Link{hotel}, Internal: []string{"corp.example"}}, []string{"corp.example", "lan"}},
		{"VPN", Plan{Links: []platform.Link{hotel, vpn}, Internal: []string{"corp.example"}}, []string{"ad.example", "corp.example", "lan"}},
		{"whatever the state", Plan{Links: []platform.Link{hotel, vpn}, Mode: ToStale}, []string{"ad.example", "corp.example", "lan"}},
	} {
		if got := c.plan.KeepSuffix(); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestNAT64: the prefixes of RFC 6052, section 2.4, there and back.
func TestNAT64(t *testing.T) {
	for _, c := range []struct{ prefix, addr string }{
		{"2001:db8::/32", "2001:db8:c000:aa::"}, {"2001:db8:100::/40", "2001:db8:1c0:0:aa::"}, {"2001:db8:122::/48", "2001:db8:122:c000:0:aa00::"},
		{"2001:db8:122:300::/56", "2001:db8:122:3c0:0:aa::"}, {"2001:db8:122:344::/64", "2001:db8:122:344:c0:0:aa00::"},
		{"2001:db8:122:344::/96", "2001:db8:122:344::c000:aa"}, {"64:ff9b::/96", "64:ff9b::192.0.0.170"},
	} {
		prefix, addr := netip.MustParsePrefix(c.prefix), netip.MustParseAddr(c.addr)
		if got := Embed(prefix, nat64Known[0]); got != addr {
			t.Errorf("%s: Embed = %v, want %v", c.prefix, got, addr)
		}
		m := &dns.Msg{Answer: []dns.RR{&dns.AAAA{Hdr: dns.RR_Header{Rrtype: dns.TypeAAAA}, AAAA: addr.AsSlice()}}}
		if got, ok := NAT64Prefix(m); !ok || got != prefix {
			t.Errorf("%s: NAT64Prefix = %v, %v", c.prefix, got, ok)
		}
	}
	for _, addr := range []string{"2001:db8::1", "::ffff:192.0.0.170"} {
		m := &dns.Msg{Answer: []dns.RR{&dns.AAAA{AAAA: netip.MustParseAddr(addr).AsSlice()}}}
		if got, ok := NAT64Prefix(m); ok {
			t.Errorf("%s has the prefix %v", addr, got)
		}
	}
	if _, ok := NAT64Prefix(new(dns.Msg)); ok {
		t.Error("an empty answer has a prefix")
	}
}
