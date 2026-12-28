package oslinux

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// linkName is the agent's own link in the mode with systemd-resolved.
const linkName = "kudurru0"

// domain is a domain of a link in systemd-resolved: a search domain, or with Route one
// that only takes queries. An empty Name is every name.
type domain struct {
	Name  string `json:"name"`
	Route bool   `json:"route,omitzero"`
}

// linkDNS is what the resolver of the system knows about a link.
type linkDNS struct {
	servers []netip.AddrPort
	domains []domain
}

// facts are everything that a platform.Network is made of.
type facts struct {
	kernel kernelState
	// dns is by the index of the link; 0 is for servers that belong to no link.
	dns map[int]linkDNS
	// vpn has the names of the links that NetworkManager calls a VPN.
	vpn map[string]bool
	// macs remembers the hardware address of a gateway while the kernel has forgotten it,
	// so that a quiet network does not look like another one.
	macs map[gateway]string
}

type gateway struct {
	oif  int
	addr netip.Addr
}

// tunnels are the kinds of links that VPN clients use, physical those that stand for
// hardware. Everything else belongs to containers and virtual machines.
var (
	tunnels  = []string{"tun", "wireguard", "amneziawg", "ovpn", "ipip", "gre", "ip6gre", "ip6tnl", "sit", "vti", "vti6", "xfrm", "ipsec"}
	physical = []string{"", "bond", "team", "vlan", "wwan", "rmnet", "ipoib", "dsa", "hsr"}
)

func (f *facts) kindOf(l kernelLink) platform.LinkKind {
	switch {
	case f.vpn[l.name]:
		return platform.LinkVPN
	case l.kind == "tun" && l.master != 0: // the network card of a virtual machine
		return platform.LinkVirtual
	case l.hardware == arpPPP:
		// A modem and PPPoE use it, and so do old VPNs. A VPN needs another way out.
		for _, r := range f.kernel.defaults(func(i int) bool { return i == l.index }) {
			if r.gateway.IsValid() {
				return platform.LinkVPN
			}
		}
		return platform.LinkPhysical
	case slices.Contains(tunnels, l.kind):
		return platform.LinkVPN
	case slices.Contains(physical, l.kind):
		return platform.LinkPhysical
	default:
		return platform.LinkVirtual
	}
}

// network makes the platform.Network. The result depends on the facts alone and not on
// their order, so two equal networks compare as equal.
func (f *facts) network() platform.Network {
	own := 0
	for _, l := range f.kernel.links {
		if l.name == linkName {
			own = l.index
		}
	}
	skip := func(index int) bool { return index == own }
	defaults := f.kernel.defaults(skip)

	dns := map[int]linkDNS{}
	for index, d := range f.dns {
		if index != 0 && index != own {
			dns[index] = d
		}
	}
	f.spread(dns, defaults, skip)

	var n platform.Network
	for _, l := range f.kernel.links {
		if l.index == own || l.hardware == arpLoopback || l.flags&flagLoopback != 0 || l.flags&flagUp == 0 {
			continue
		}
		d := dns[l.index]
		out := platform.Link{
			Index: l.index, Name: l.name, Kind: f.kindOf(l), Resolvers: d.servers,
			Default: slices.ContainsFunc(defaults, func(r route) bool { return r.oif == l.index }),
		}
		for _, s := range d.domains {
			if !slices.Contains(out.Suffixes, s.Name) {
				out.Suffixes = append(out.Suffixes, s.Name)
			}
		}
		useful := out.Default || len(out.Resolvers) > 0 || len(out.Suffixes) > 0
		if useful || out.Kind != platform.LinkVirtual && f.kernel.addressed[l.index] {
			n.Links = append(n.Links, out)
		}
	}
	rank := func(l platform.Link) int {
		if i := slices.IndexFunc(defaults, func(r route) bool { return r.oif == l.Index }); i >= 0 {
			return i
		}
		return len(defaults)
	}
	slices.SortFunc(n.Links, func(a, b platform.Link) int {
		if x, y := rank(a), rank(b); x != y {
			return x - y
		}
		return a.Index - b.Index
	})
	if len(n.Links) > 0 {
		n.ID = f.identity(defaults, skip)
	}
	return n
}

// spread gives the servers that belong to no link to the links over which they are
// reached: the servers of /etc/resolv.conf, and those of resolved.conf, which only count
// here when the link with the default route has none of its own.
func (f *facts) spread(dns map[int]linkDNS, defaults []route, skip func(int) bool) {
	whole := f.dns[0]
	if len(whole.servers) == 0 {
		return
	}
	first := 0
	if len(defaults) > 0 {
		first = defaults[0].oif
		if len(dns[first].servers) > 0 {
			return
		}
	}
	searches := false
	for _, s := range whole.servers {
		index := first
		if !s.Addr().IsLoopback() { // a resolver on this machine is no matter of a link
			if r, ok := f.kernel.hop(s.Addr(), skip); ok {
				index = r.oif
			}
		}
		if index == 0 {
			continue
		}
		d := dns[index]
		d.servers = append(d.servers, s)
		if !searches {
			d.domains, searches = append(d.domains, whole.domains...), true
		}
		dns[index] = d
	}
}

// identity tells networks apart by the gateway of the preferred default route. A modem
// has none, so its link stands for it; a network without a way out is known by its
// addresses.
func (f *facts) identity(defaults []route, skip func(int) bool) string {
	name := func(index int) string {
		i := slices.IndexFunc(f.kernel.links, func(l kernelLink) bool { return l.index == index })
		if i < 0 {
			return ""
		}
		return f.kernel.links[i].name
	}
	what := ""
	if len(defaults) > 0 {
		r := defaults[0]
		// The translator of an IPv6-only network has the same IPv4 gateway everywhere.
		if i := slices.IndexFunc(defaults, func(r route) bool { return !platform.CLAT(r.gateway) }); i > 0 {
			r = defaults[i]
		}
		if what = "link " + name(r.oif); r.gateway.IsValid() {
			what = "gateway " + r.gateway.String() + " " + f.mac(gateway{r.oif, r.gateway})
		}
	} else {
		var local []string
		for _, r := range f.kernel.routes {
			if r.table == tableMain && !r.gateway.IsValid() && !skip(r.oif) && !r.dst.Addr().IsLinkLocalUnicast() {
				local = append(local, name(r.oif)+" "+r.dst.String())
			}
		}
		slices.Sort(local)
		what = "local " + strings.Join(slices.Compact(local), ",")
	}
	sum := sha256.Sum256([]byte(what))
	return hex.EncodeToString(sum[:16])
}

func (f *facts) mac(g gateway) string {
	for _, n := range f.kernel.neighbors {
		if n.oif == g.oif && n.addr == g.addr {
			if f.macs != nil {
				clear(f.macs) // one gateway is enough
				f.macs[g] = n.mac
			}
			return n.mac
		}
	}
	return f.macs[g]
}

// taken is on every link from which the agent has taken a domain. No program asks for such
// a name. It tells the list of the agent from one that a network manager has set since, also
// when that one is empty.
var taken = domain{Name: "taken.kudurru-agent.internal", Route: true}

// kept are the domains that may stay on their link: those of the target. The agent takes
// the others, which would take their names away from the server.
func kept(announced []domain, keep []string) []domain {
	out := []domain{}
	for _, d := range announced {
		if d.Name != "" && slices.Contains(keep, d.Name) {
			out = append(out, d)
		}
	}
	if len(out) == len(announced) {
		return out
	}
	return append(out, taken)
}
