package oswin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// adapter is what GetAdaptersAddresses says about one interface.
type adapter struct {
	Index       int
	ID          string // the GUID
	Name        string // as its user sees it, such as "Ethernet 2"; never the name of a Wi-Fi
	Description string // of the driver
	Type        uint32 // the ifType of IANA
	Tunnel      uint32 // the kind of a tunnel of Windows itself, or 0
	Up          bool
	LUID        uint64
	Metric4     uint32 // for IPv4
	Metric6     uint32
	DHCP        netip.Addr
	Resolvers   []netip.Addr
	Suffixes    []string
}

// The values of adapter.Type and adapter.Tunnel that matter.
const (
	typePPP      = 23
	typeLoopback = 24
	typeVirtual  = 53 // "proprietary virtual": Wintun and most clients of VPNs
	typeTunnel   = 131
	tunnel6to4   = 11
	tunnelISATAP = 13
	tunnelTeredo = 14
)

// vpnDrivers and virtualDrivers are words in the descriptions of adapters that Windows
// calls Ethernet. They are compared in lower case.
var (
	vpnDrivers = []string{
		"wintun", "wireguard", "tap-windows", "tap-win", "openvpn", "tailscale", "zerotier", "nordlynx", "anyconnect", "cisco secure client",
		"pangp", "globalprotect", "fortinet", "forticlient", "juniper", "pulse secure", "ivanti", "check point", "sonicwall", "zscaler", "f5 networks", "netskope",
		"warp", "softether", "vpn",
	}
	virtualDrivers = []string{"hyper-v", "vmware", "virtualbox", "docker", "wsl", "npcap", "parallels", "bluetooth"}
)

func matches(text string, words []string) bool {
	text = strings.ToLower(text)
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) })
}

// kind classifies an adapter. A virtual one with the default route is the way to the
// network: an external switch of Hyper-V takes the place of the network card.
func (a adapter) kind(isDefault bool) platform.LinkKind {
	about := a.Description + " " + a.Name
	switch {
	case a.Type == typePPP || a.Type == typeTunnel || a.Type == typeVirtual || matches(about, vpnDrivers):
		return platform.LinkVPN
	case !isDefault && matches(about, virtualDrivers):
		return platform.LinkVirtual
	default:
		return platform.LinkPhysical
	}
}

// ignored says that an adapter is no link: the loopback, one that is down, and the
// tunnels with which Windows itself carries IPv6.
func (a adapter) ignored() bool {
	return !a.Up || a.Type == typeLoopback || a.Tunnel == tunnel6to4 || a.Tunnel == tunnelISATAP || a.Tunnel == tunnelTeredo
}

// route is one entry of the routing table with the metric of its interface added.
type route struct {
	Index   int
	To      netip.Prefix
	Gateway netip.Addr
	Metric  uint32
}

// defaultRoute is the route for the Internet: the one with the lowest metric for
// everything. A pair of routes for the two halves of all addresses wins, because it is
// more specific; clients of VPNs use that. IPv4 decides when there is any.
func defaultRoute(routes []route) (route, bool) {
	for _, all := range []netip.Prefix{netip.PrefixFrom(netip.IPv4Unspecified(), 0), netip.PrefixFrom(netip.IPv6Unspecified(), 0)} {
		low := netip.PrefixFrom(all.Addr(), 1)
		high := netip.MustParsePrefix("128.0.0.0/1")
		if all.Addr().Is6() {
			high = netip.MustParsePrefix("8000::/1")
		}
		best, score := route{}, uint64(math.MaxUint64)
		for _, r := range routes {
			switch {
			case r.To == low && slices.ContainsFunc(routes, func(o route) bool { return o.To == high && o.Index == r.Index }):
			case r.To == all && best.To != low:
			default:
				continue
			}
			if n := uint64(r.Metric); n < score || r.To == low && best.To != low {
				best, score = r, n
			}
		}
		if score != math.MaxUint64 {
			return best, true
		}
	}
	return route{}, false
}

// usable drops what is no DNS server of the network: the agent's own addresses, and the
// ones that Windows shows for an interface without any.
func usable(a netip.Addr) bool {
	switch {
	case !a.IsValid() || a.IsUnspecified() || a.IsMulticast():
		return false
	case a.IsLoopback():
		// Another resolver on this machine has the first address. All others are, or may
		// become, the stub.
		return a.Unmap() == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || a == netip.IPv6Loopback()
	default:
		return !siteLocal.Contains(a.WithZone(""))
	}
}

// siteLocal holds fec0:0:0:ffff::1 to ::3, which Windows asks when it knows no server.
var siteLocal = netip.MustParsePrefix("fec0::/10")

// suffixes are the domains that parse (11.10, rule 5), in lower case.
func suffixes(list []string) []string {
	var out []string
	for _, s := range list {
		s = strings.ToLower(strings.Trim(s, ". "))
		if deviceproto.ValidDomain(s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// links makes what the core sees of the network. foreign are the name resolution rules of
// other programs.
func links(adapters []adapter, routes []route, foreign []rule) []platform.Link {
	way, online := defaultRoute(routes)
	var out []platform.Link
	for _, a := range adapters {
		if a.ignored() {
			continue
		}
		l := platform.Link{Index: a.Index, Name: a.Name, Default: online && way.Index == a.Index, Suffixes: suffixes(a.Suffixes)}
		l.Kind = a.kind(l.Default)
		for _, r := range a.Resolvers {
			if usable(r) {
				if at := netip.AddrPortFrom(r, 53); !slices.Contains(l.Resolvers, at) {
					l.Resolvers = append(l.Resolvers, at)
				}
			}
		}
		out = append(out, l)
	}
	for _, r := range foreign {
		claim(out, r)
	}
	return out
}

// claim adds the domains of a name resolution rule to the VPN whose servers it names.
// Windows asks those servers itself; the stub needs to know them for programs that ask it
// directly.
func claim(links []platform.Link, r rule) {
	var names []string
	for _, n := range r.Names {
		if rest, ok := strings.CutPrefix(n, "."); ok && rest != "" {
			names = append(names, rest)
		}
	}
	if names = suffixes(names); len(names) == 0 {
		return
	}
	vpn, found, only := -1, false, true
	for i, l := range links {
		if l.Kind != platform.LinkVPN || len(l.Resolvers) == 0 {
			continue
		}
		serves := slices.ContainsFunc(l.Resolvers, func(at netip.AddrPort) bool {
			return slices.Contains(strings.FieldsFunc(r.Servers, func(c rune) bool { return c == ';' || c == ',' || c == ' ' }), at.Addr().String())
		})
		if serves && !found {
			vpn, found = i, true
		} else if !found {
			only = vpn < 0
			vpn = i
		}
	}
	if vpn < 0 || !found && !only {
		return
	}
	for _, n := range names {
		if !slices.Contains(links[vpn].Suffixes, n) {
			links[vpn].Suffixes = append(links[vpn].Suffixes, n)
		}
	}
}

// networkID tells networks apart (platform.Network.ID): the gateway with its hardware
// address and the DHCP server. A link without a gateway, such as a modem, is known by its
// adapter. It is empty while there is no way out.
func networkID(adapters []adapter, routes []route, hardware func(route) string) string {
	way, online := defaultRoute(routes)
	if !online {
		return ""
	}
	if platform.CLAT(way.Gateway) {
		// The translator of an IPv6-only network has the same IPv4 gateway everywhere; the
		// IPv6 router tells the networks apart.
		if v6, ok := defaultRoute(slices.DeleteFunc(slices.Clone(routes), func(r route) bool { return r.To.Addr().Is4() })); ok && v6.Gateway.IsValid() && !v6.Gateway.IsUnspecified() {
			way = v6
		}
	}
	i := slices.IndexFunc(adapters, func(a adapter) bool { return a.Index == way.Index })
	if i < 0 || adapters[i].ignored() {
		return ""
	}
	a := adapters[i]
	gateway, mac, dhcp := "", "", ""
	if way.Gateway.IsValid() && !way.Gateway.IsUnspecified() {
		gateway, mac = way.Gateway.WithZone("").String(), hardware(way)
	}
	if a.DHCP.IsValid() {
		dhcp = a.DHCP.String()
	}
	if gateway == "" {
		dhcp += " " + a.ID
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%s", gateway, mac, dhcp))
	return hex.EncodeToString(sum[:16])
}
