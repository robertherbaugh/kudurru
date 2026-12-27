package osdarwin

import (
	"net/netip"
	"reflect"
	"slices"
	"testing"
	"time"
)

const (
	resolversText = `DNS configuration

resolver #1
  search domain[0] : lan
  nameserver[0] : 192.168.1.1
  nameserver[1] : 192.168.1.2
  if_index : 4 (en0)
  flags    : Request A records, Request AAAA records
  reach    : 0x00020002 (Reachable,Directly Reachable Address)

resolver #2
  domain   : corp.example
  nameserver[0] : 10.0.0.1
  if_index : 20 (utun4)
  flags    : Supplemental, Request A records
  order    : 101800

resolver #3
  domain   : local
  options  : mdns
  timeout  : 5
  order    : 300000

resolver #4
  domain   : bad..domain$(x)
  nameserver[0] : 10.0.0.9
  if_index : 20 (utun4)

DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 192.168.1.1
  if_index : 4 (en0)
  flags    : Scoped, Request A records
`
	leaseText = `op = BOOTREPLY
htype = 1
ciaddr = 0.0.0.0
yiaddr = 192.168.1.77
options:
Options count is 7
dhcp_message_type (uint8): ACK 0x5
server_identifier (ip): 192.168.1.1
lease_time (uint32): 0x15180
router (ip_mult): {192.168.1.1}
domain_name_server (ip_mult): {192.168.1.1, 192.168.1.2, 127.0.0.1}
domain_name (string): LAN
domain_search (dns_namelist): {home.example., bad domain, $(reboot)}
end (none):
`
	routeText = `   route to: default
destination: default
       mask: default
    gateway: 192.168.1.1
  interface: en0
      flags: <UP,GATEWAY,DONE,STATIC,PRCLONING,GLOBAL>
`
)

func TestParseServices(t *testing.T) {
	got := parseServices(`An asterisk (*) denotes that a network service is disabled.
(1) Wi-Fi
(Hardware Port: Wi-Fi, Device: en0)

(2) A (strange) name, Device: x)
(Hardware Port: USB 10/100/1000 LAN, Device: en5)

(*) Thunderbolt Bridge
(Hardware Port: Thunderbolt Bridge, Device: bridge0)

(3) My VPN
(Hardware Port: L2TP, Device: )
`)
	want := []service{{"Wi-Fi", "en0", false}, {"A (strange) name, Device: x)", "en5", false}, {"Thunderbolt Bridge", "bridge0", true}, {"My VPN", "", false}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	if got := parseServices(""); got != nil {
		t.Errorf("%+v", got)
	}
}

func TestParseServers(t *testing.T) {
	if got := parseServers("There aren't any DNS Servers set on Wi-Fi.\n"); got != nil {
		t.Errorf("%q", got)
	}
	if got := parseServers("9.9.9.9\n2620:FE::FE\n"); !slices.Equal(got, []string{"9.9.9.9", "2620:fe::fe"}) {
		t.Errorf("%q", got)
	}
}

func TestParseLease(t *testing.T) {
	got := parseLease(leaseText)
	want := lease{Server: netip.MustParseAddr("192.168.1.1"), Resolvers: []netip.Addr{netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("192.168.1.2")}, Suffixes: []string{"lan", "home.example"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestParseResolvers(t *testing.T) {
	got := parseResolvers(resolversText)
	a := netip.MustParseAddr
	want := []resolver{
		{Servers: []netip.Addr{a("192.168.1.1"), a("192.168.1.2")}, Index: 4, Device: "en0"},
		{Domain: "corp.example", Servers: []netip.Addr{a("10.0.0.1")}, Index: 20, Device: "utun4"},
		{Servers: []netip.Addr{a("192.168.1.1")}, Index: 4, Device: "en0", Scoped: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestParseOthers(t *testing.T) {
	if got := parseRoute(routeText); got.Device != "en0" || got.Gateway != netip.MustParseAddr("192.168.1.1") {
		t.Errorf("%+v", got)
	}
	if got := parseRoute("    gateway: link#20\n  interface: utun4\n"); got.Device != "utun4" || got.Gateway.IsValid() {
		t.Errorf("%+v", got)
	}
	if got := parseRoute("    gateway: fe80::1%en0\n  interface: en0\n"); got.Gateway.Zone() != "en0" {
		t.Errorf("%+v", got)
	}
	if got := parseHardware("? (192.168.1.1) at A4:91:b1:0:1:2 on en0 ifscope [ethernet]"); got != "a4:91:b1:0:1:2" {
		t.Errorf("%q", got)
	}
	if got := parseHardware("? (192.168.1.1) at (incomplete) on en0"); got != "" {
		t.Errorf("%q", got)
	}
	if got := parseMachineID("      \"IOPlatformUUID\" = \"4C4C4544-0042-3510-8052-B4C04F564433\"\n"); got != "4C4C4544-0042-3510-8052-B4C04F564433" {
		t.Errorf("%q", got)
	}
	if parseMachineID("nothing") != "" {
		t.Error("an ID out of nothing")
	}
	if got := parseHolders("p100\ncdnsmasq\nn127.0.0.1:53\np200\nckudurru-agent\nn*:53\np300\ncdnsmasq\n", "200"); !slices.Equal(got, []string{"dnsmasq"}) {
		t.Errorf("%q", got)
	}
}

func TestKind(t *testing.T) {
	for name, want := range map[string]string{
		"en0": "physical", "en12": "physical", "pdp_ip0": "physical", "utun4": "vpn", "ppp0": "vpn", "ipsec0": "vpn", "bridge100": "virtual", "vmnet8": "virtual", "ap1": "virtual",
		"lo0": "", "awdl0": "", "llw0": "", "anpi0": "", "gif0": "", "enx": "", "stf0": "",
	} {
		got := ""
		if k, ok := kind(name); ok {
			got = k.String()
		}
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if slept(6*time.Second, 5*time.Second) || !slept(time.Hour, 5*time.Second) || slept(-time.Hour, 5*time.Second) {
		t.Error("sleep")
	}
}
