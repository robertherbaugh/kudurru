package oswin

import (
	"net/netip"
	"reflect"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

func addrs(list ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range list {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func to(index int, prefix, gateway string, metric uint32) route {
	r := route{Index: index, To: netip.MustParsePrefix(prefix), Metric: metric}
	if gateway != "" {
		r.Gateway = netip.MustParseAddr(gateway)
	}
	return r
}

func TestKind(t *testing.T) {
	for _, c := range []struct {
		about     string
		ifType    uint32
		isDefault bool
		want      platform.LinkKind
	}{
		{"Intel(R) Wi-Fi 6E AX211 160MHz", 71, true, platform.LinkPhysical},
		{"Realtek PCIe GbE Family Controller", 6, false, platform.LinkPhysical},
		{"WireGuard Tunnel", typeVirtual, false, platform.LinkVPN},
		{"Wintun Userspace Tunnel", typeVirtual, true, platform.LinkVPN},
		{"TAP-Windows Adapter V9", 6, false, platform.LinkVPN},
		{"PANGP Virtual Ethernet Adapter Secure", 6, true, platform.LinkVPN},
		{"Cisco AnyConnect Virtual Miniport Adapter for Windows x64", 6, false, platform.LinkVPN},
		{"WAN Miniport (IKEv2)", typeTunnel, true, platform.LinkVPN},
		{"Office", typePPP, false, platform.LinkVPN},
		{"Hyper-V Virtual Ethernet Adapter", 6, false, platform.LinkVirtual},
		{"Hyper-V Virtual Ethernet Adapter #2", 6, true, platform.LinkPhysical},
		{"VMware Virtual Ethernet Adapter for VMnet8", 6, false, platform.LinkVirtual},
		{"Bluetooth Device (Personal Area Network)", 6, false, platform.LinkVirtual},
		{"Bluetooth Device (Personal Area Network)", 6, true, platform.LinkPhysical},
	} {
		if got := (adapter{Description: c.about, Type: c.ifType}).kind(c.isDefault); got != c.want {
			t.Errorf("%s, default %v: %s, want %s", c.about, c.isDefault, got, c.want)
		}
	}
}

func TestDefaultRoute(t *testing.T) {
	for name, c := range map[string]struct {
		routes []route
		want   int // 0: none
	}{
		"offline":        {[]route{to(1, "127.0.0.0/8", "", 1), to(4, "192.168.1.0/24", "", 1)}, 0},
		"lowest metric":  {[]route{to(4, "0.0.0.0/0", "192.168.1.1", 50), to(5, "0.0.0.0/0", "192.168.2.1", 25)}, 5},
		"two halves":     {[]route{to(4, "0.0.0.0/0", "192.168.1.1", 5), to(9, "0.0.0.0/1", "10.8.0.1", 300), to(9, "128.0.0.0/1", "10.8.0.1", 300)}, 9},
		"halves first":   {[]route{to(9, "128.0.0.0/1", "10.8.0.1", 300), to(9, "0.0.0.0/1", "10.8.0.1", 300), to(4, "0.0.0.0/0", "192.168.1.1", 5)}, 9},
		"one half":       {[]route{to(4, "0.0.0.0/0", "192.168.1.1", 5), to(9, "0.0.0.0/1", "10.8.0.1", 1)}, 4},
		"IPv4 decides":   {[]route{to(7, "::/0", "fe80::1", 1), to(4, "0.0.0.0/0", "192.168.1.1", 500)}, 4},
		"IPv6 only":      {[]route{to(7, "::/0", "fe80::1", 1), to(8, "::/0", "fe80::2", 2)}, 7},
		"IPv6 halves":    {[]route{to(7, "::/0", "fe80::1", 1), to(8, "::/1", "", 9), to(8, "8000::/1", "", 9)}, 8},
		"largest metric": {[]route{to(4, "0.0.0.0/0", "192.168.1.1", 1<<32-1)}, 4},
	} {
		got, ok := defaultRoute(c.routes)
		if got.Index != c.want || ok != (c.want != 0) {
			t.Errorf("%s: interface %d, %v", name, got.Index, ok)
		}
	}
}

func TestLinks(t *testing.T) {
	adapters := []adapter{
		{Index: 1, Type: typeLoopback, Name: "Loopback Pseudo-Interface 1", Up: true, Resolvers: addrs("fec0:0:0:ffff::1")},
		{Index: 4, Type: 71, Name: "Wi-Fi", Up: true, Resolvers: addrs("192.168.1.1", "192.168.1.1", "127.0.0.55", "fe80::1%4"), Suffixes: []string{"Home.ARPA", "home.arpa.", "evil\nname", "-x-", ""}},
		{Index: 5, Type: 6, Name: "Ethernet", Up: false, Resolvers: addrs("192.168.9.1")},
		{Index: 9, Type: typeVirtual, Name: "Office", Description: "WireGuard Tunnel", Up: true, Resolvers: addrs("10.0.0.1")},
		{Index: 11, Type: typeTunnel, Tunnel: tunnelTeredo, Name: "Teredo", Up: true},
		{Index: 12, Type: 6, Name: "vEthernet (Default Switch)", Description: "Hyper-V Virtual Ethernet Adapter", Up: true, Resolvers: addrs("fec0:0:0:ffff::1", "fec0:0:0:ffff::2%1")},
	}
	routes := []route{to(4, "0.0.0.0/0", "192.168.1.1", 50), to(9, "10.0.0.0/8", "", 5)}
	foreign := []rule{{Names: []string{".Corp.Example", ".", "host.example", ".bad name"}, Servers: "10.0.0.1"}}
	at := netip.MustParseAddrPort
	want := []platform.Link{
		{Index: 4, Name: "Wi-Fi", Default: true, Resolvers: []netip.AddrPort{at("192.168.1.1:53"), at("[fe80::1%4]:53")}, Suffixes: []string{"home.arpa"}},
		{Index: 9, Name: "Office", Kind: platform.LinkVPN, Resolvers: []netip.AddrPort{at("10.0.0.1:53")}, Suffixes: []string{"corp.example"}},
		{Index: 12, Name: "vEthernet (Default Switch)", Kind: platform.LinkVirtual},
	}
	if got := links(adapters, routes, foreign); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got := links(nil, nil, foreign); got != nil {
		t.Errorf("offline: %+v", got)
	}
}

func TestClaim(t *testing.T) {
	vpn := func(resolver string) platform.Link {
		return platform.Link{Kind: platform.LinkVPN, Resolvers: []netip.AddrPort{netip.MustParseAddrPort(resolver)}}
	}
	r := rule{Names: []string{".corp.example"}, Servers: "10.0.0.1;10.0.0.2"}
	for name, c := range map[string]struct {
		links []platform.Link
		want  int // -1: none
	}{
		"server":       {[]platform.Link{vpn("10.9.0.1:53"), vpn("10.0.0.2:53")}, 1},
		"the only VPN": {[]platform.Link{{}, vpn("10.9.0.1:53")}, 1},
		"two VPNs":     {[]platform.Link{vpn("10.9.0.1:53"), vpn("10.8.0.1:53")}, -1},
		"no VPN":       {[]platform.Link{{Resolvers: []netip.AddrPort{netip.MustParseAddrPort("10.0.0.1:53")}}}, -1},
	} {
		claim(c.links, r)
		for i, l := range c.links {
			if (len(l.Suffixes) == 1) != (i == c.want) {
				t.Errorf("%s: link %d has %v", name, i, l.Suffixes)
			}
		}
	}
}

func TestUsable(t *testing.T) {
	for s, want := range map[string]bool{
		"192.168.1.1": true, "2001:db8::1": true, "fe80::1%3": true, "127.0.0.1": true, "::1": true,
		"127.0.0.55": false, "127.0.0.56": false, "127.53.0.55": false, "0.0.0.0": false, "::": false, "fec0:0:0:ffff::1": false, "fec0:0:0:ffff::3%1": false, "224.0.0.251": false,
	} {
		if usable(netip.MustParseAddr(s)) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
	if usable(netip.Addr{}) {
		t.Error("no address is usable")
	}
}

func TestNetworkID(t *testing.T) {
	mac := func(s string) func(route) string { return func(route) string { return s } }
	home := []adapter{{Index: 4, ID: "{A}", Up: true, DHCP: netip.MustParseAddr("192.168.1.1")}}
	way := []route{to(4, "0.0.0.0/0", "192.168.1.1", 50)}
	id := networkID(home, way, mac("aa"))
	if len(id) != 32 || id != networkID(home, way, mac("aa")) {
		t.Fatalf("ID %q", id)
	}
	other := []adapter{{Index: 4, ID: "{A}", Up: true, DHCP: netip.MustParseAddr("192.168.1.2")}}
	for name, got := range map[string]string{
		"router":  networkID(home, way, mac("bb")),
		"gateway": networkID(home, []route{to(4, "0.0.0.0/0", "192.168.1.254", 50)}, mac("aa")),
		"DHCP":    networkID(other, way, mac("aa")),
	} {
		if got == id || got == "" {
			t.Errorf("another %s has the ID %q", name, got)
		}
	}
	modem := []route{to(4, "0.0.0.0/0", "0.0.0.0", 50)}
	if a, b := networkID(home, modem, nil), networkID([]adapter{{Index: 4, ID: "{B}", Up: true}}, modem, nil); a == "" || a == b {
		t.Errorf("two modems: %q and %q", a, b)
	}
	if got := networkID(home, nil, nil); got != "" {
		t.Errorf("offline: %q", got)
	}
	if got := networkID(nil, way, nil); got != "" {
		t.Errorf("a route without its interface: %q", got)
	}
	// IPv6-only networks with 464XLAT: the IPv4 gateway is 192.0.0.1 on each of them, and
	// there is no DHCPv4. The IPv6 router tells them apart.
	phone := []adapter{{Index: 7, ID: "{W}", Up: true}}
	xlat := []route{to(7, "0.0.0.0/0", "192.0.0.1", 25), to(7, "::/0", "fe80::98e8:59ff:fe06:6464", 25)}
	router := func(mac string) func(route) string {
		return func(r route) string { return map[string]string{"fe80::98e8:59ff:fe06:6464": mac}[r.Gateway.String()] }
	}
	byRouter := router("9ae859066464")
	a := networkID(phone, xlat, byRouter)
	b := networkID(phone, xlat, router("020000000001"))
	if a == "" || a == b {
		t.Errorf("two phones: %q and %q", a, b)
	}
	if got := networkID(phone, xlat[:1], byRouter); got == "" || got == a {
		t.Errorf("without an IPv6 route: %q", got)
	}
}
