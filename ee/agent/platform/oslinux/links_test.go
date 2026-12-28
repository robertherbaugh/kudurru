package oslinux

import (
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

func addrPorts(s ...string) []netip.AddrPort {
	var out []netip.AddrPort
	for _, a := range s {
		out = append(out, netip.MustParseAddrPort(a))
	}
	return out
}

func through(oif, metric int, dst, gateway string) route {
	r := route{dst: netip.MustParsePrefix(dst), oif: oif, metric: metric, table: tableMain}
	if gateway != "" {
		r.gateway = netip.MustParseAddr(gateway)
	}
	return r
}

func TestKinds(t *testing.T) {
	for _, c := range []struct {
		name   string
		link   kernelLink
		vpn    bool
		routes []route
		want   platform.LinkKind
	}{
		{"Ethernet", kernelLink{index: 2, name: "eth0", hardware: 1}, false, nil, platform.LinkPhysical},
		{"WireGuard", kernelLink{index: 2, name: "wg0", kind: "wireguard", hardware: arpNoneForTests}, false, nil, platform.LinkVPN},
		{"a tunnel", kernelLink{index: 2, name: "tun0", kind: "tun", hardware: arpNoneForTests}, false, nil, platform.LinkVPN},
		{"the card of a virtual machine", kernelLink{index: 2, name: "vnet0", kind: "tun", master: 9}, false, nil, platform.LinkVirtual},
		{"Docker", kernelLink{index: 2, name: "docker0", kind: "bridge", hardware: 1}, false, nil, platform.LinkVirtual},
		{"a modem", kernelLink{index: 2, name: "ppp0", hardware: arpPPP}, false, []route{through(2, 0, "0.0.0.0/0", "")}, platform.LinkPhysical},
		{"an old VPN", kernelLink{index: 2, name: "ppp0", hardware: arpPPP}, false, []route{through(2, 0, "0.0.0.0/0", ""), through(3, 100, "0.0.0.0/0", "192.168.1.1")}, platform.LinkVPN},
		{"NetworkManager knows better", kernelLink{index: 2, name: "eth1", hardware: 1}, true, nil, platform.LinkVPN},
		{"a VLAN", kernelLink{index: 2, name: "eth0.5", kind: "vlan", hardware: 1}, false, nil, platform.LinkPhysical},
	} {
		f := facts{kernel: kernelState{links: []kernelLink{c.link}, routes: c.routes}, vpn: map[string]bool{c.link.name: c.vpn}}
		if got := f.kindOf(c.link); got != c.want {
			t.Errorf("%s is %v, not %v", c.name, got, c.want)
		}
	}
}

const arpNoneForTests = 0xfffe

// office is a laptop at two networks, with a VPN, a container bridge and the agent's link.
func office() facts {
	up := uint32(flagUp)
	return facts{
		kernel: kernelState{
			links: []kernelLink{
				{index: 1, name: "lo", hardware: arpLoopback, flags: up | flagLoopback},
				{index: 2, name: "eth0", hardware: 1, flags: up},
				{index: 3, name: "wlan0", hardware: 1, flags: up},
				{index: 4, name: "eth1", hardware: 1}, // down
				{index: 5, name: "docker0", kind: "bridge", hardware: 1, flags: up},
				{index: 6, name: "tun0", kind: "tun", hardware: arpNoneForTests, flags: up},
				{index: 7, name: linkName, kind: "tun", hardware: arpNoneForTests, flags: up},
			},
			addressed: map[int]bool{2: true, 3: true, 5: true, 6: true, 7: true},
			routes: []route{
				through(3, 600, "0.0.0.0/0", "192.168.1.1"), through(2, 100, "0.0.0.0/0", "10.0.0.1"),
				through(6, 50, "10.9.0.0/16", ""), through(2, 100, "10.0.0.0/24", ""), through(5, 0, "172.17.0.0/16", ""),
			},
			neighbors: []neighbor{{oif: 2, addr: netip.MustParseAddr("10.0.0.1"), mac: "\x01\x02"}},
		},
		dns: map[int]linkDNS{
			2: {servers: addrPorts("10.0.0.1:53"), domains: []domain{{Name: "corp.example"}}},
			6: {servers: addrPorts("10.9.0.1:53"), domains: []domain{{Name: "db.example", Route: true}, {Route: true}}},
			7: {servers: addrPorts("127.0.0.55:53"), domains: []domain{{Route: true}}},
		},
		macs: map[gateway]string{},
	}
}

func TestNetwork(t *testing.T) {
	f := office()
	n := f.network()
	want := []platform.Link{
		{Index: 2, Name: "eth0", Default: true, Resolvers: addrPorts("10.0.0.1:53"), Suffixes: []string{"corp.example"}},
		{Index: 3, Name: "wlan0", Default: true},
		{Index: 6, Name: "tun0", Kind: platform.LinkVPN, Resolvers: addrPorts("10.9.0.1:53"), Suffixes: []string{"db.example", ""}},
	}
	if !reflect.DeepEqual(n.Links, want) {
		t.Errorf("got  %+v\nwant %+v", n.Links, want)
	}
	if len(n.ID) != 32 {
		t.Errorf("ID %q", n.ID)
	}

	// The order of the kernel does not matter.
	other := office()
	slices.Reverse(other.kernel.links)
	slices.Reverse(other.kernel.routes)
	if !reflect.DeepEqual(other.network(), n) {
		t.Error("another order is another network")
	}
	// Neither does the agent's link, nor a VPN that comes and goes.
	other = office()
	other.kernel.links = slices.DeleteFunc(other.kernel.links, func(l kernelLink) bool { return l.index >= 6 })
	if other.network().ID != n.ID {
		t.Error("a VPN is another network")
	}
	// Another router with the same address is another network; one that is only silent is not.
	other = office()
	other.kernel.neighbors[0].mac = "\x01\x03"
	if other.network().ID == n.ID {
		t.Error("another router is the same network")
	}
	f.kernel.neighbors = nil
	if f.network().ID != n.ID {
		t.Error("a silent router is another network")
	}
	// Offline.
	f = facts{kernel: kernelState{links: f.kernel.links[:1]}}
	if n := f.network(); n.ID != "" || len(n.Links) != 0 {
		t.Errorf("offline is %+v", n)
	}
}

// TestNetworkBehindCLAT: on IPv6-only networks with 464XLAT the IPv4 gateway is
// 192.0.0.1 everywhere, so the IPv6 router has to tell the networks apart.
func TestNetworkBehindCLAT(t *testing.T) {
	phone := func(mac string) facts {
		router := netip.MustParseAddr("fe80::98e8:59ff:fe06:6464")
		return facts{
			kernel: kernelState{
				links:     []kernelLink{{index: 3, name: "wlan0", hardware: 1, flags: flagUp}},
				addressed: map[int]bool{3: true},
				routes:    []route{through(3, 600, "0.0.0.0/0", "192.0.0.1"), through(3, 600, "::/0", router.String())},
				neighbors: []neighbor{{oif: 3, addr: router, mac: mac}},
			},
			dns:  map[int]linkDNS{},
			macs: map[gateway]string{},
		}
	}
	a, b := phone("\x9a\xe8"), phone("\x02\x01")
	if idA, idB := a.network().ID, b.network().ID; idA == "" || idA == idB {
		t.Errorf("two phones: %q and %q", idA, idB)
	}
}

// TestSpread: the servers of /etc/resolv.conf belong to the link over which they are
// reached.
func TestSpread(t *testing.T) {
	f := office()
	f.dns = map[int]linkDNS{0: {servers: addrPorts("10.9.0.1:53", "10.0.0.1:53", "127.0.0.1:53"), domains: []domain{{Name: "corp.example"}}}}
	n := f.network()
	at := func(name string) platform.Link {
		return n.Links[slices.IndexFunc(n.Links, func(l platform.Link) bool { return l.Name == name })]
	}
	if got := at("tun0").Resolvers; !slices.Equal(got, addrPorts("10.9.0.1:53")) {
		t.Errorf("the VPN has %v", got)
	}
	if got := at("eth0").Resolvers; !slices.Equal(got, addrPorts("10.0.0.1:53", "127.0.0.1:53")) {
		t.Errorf("the network has %v", got)
	}
	// The servers of resolved.conf do not push away those that the network announced.
	f.dns[2] = linkDNS{servers: addrPorts("10.0.0.2:53")}
	n = f.network()
	if got := at("eth0").Resolvers; !slices.Equal(got, addrPorts("10.0.0.2:53")) {
		t.Errorf("the network has %v", got)
	}
}

func TestIdentityWithoutGateway(t *testing.T) {
	modem := facts{kernel: kernelState{
		links:  []kernelLink{{index: 2, name: "ppp0", hardware: arpPPP, flags: flagUp}},
		routes: []route{through(2, 0, "0.0.0.0/0", "")}, addressed: map[int]bool{2: true},
	}}
	local := facts{kernel: kernelState{
		links:  []kernelLink{{index: 2, name: "eth0", hardware: 1, flags: flagUp}},
		routes: []route{through(2, 0, "192.168.5.0/24", "")}, addressed: map[int]bool{2: true},
	}}
	a, b := modem.network().ID, local.network().ID
	local.kernel.routes[0].dst = netip.MustParsePrefix("192.168.6.0/24")
	c := local.network().ID
	if a == "" || b == "" || c == "" || a == b || b == c {
		t.Errorf("IDs %q %q %q", a, b, c)
	}
}

func TestKept(t *testing.T) {
	in := []domain{{Route: true}, {Name: "a.example"}, {Name: "b.example", Route: true}}
	if got := kept(in, []string{"b.example", ""}); !slices.Equal(got, []domain{{Name: "b.example", Route: true}, taken}) {
		t.Errorf("got %v", got)
	}
	if got := kept(in[1:], []string{"b.example", "a.example"}); !slices.Equal(got, in[1:]) {
		t.Errorf("got %v", got)
	}
}
