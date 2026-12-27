package stub

import (
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Mode is where names without a rule of their own go; it follows from the state (11.2).
type Mode uint8

// The modes.
const (
	ToNetwork Mode = iota // the network's DNS, unfiltered
	ToServer              // the owner's server
	Hold                  // wait until the first race ends, at most HoldMax
	ToStale               // expired answers of the server, else SERVFAIL
)

// HoldMax is how long a query waits for the first connection after a start, a wake or a
// change of the network.
const HoldMax = 1500 * time.Millisecond

// Plan is everything the stub has to know to answer a query. The engine publishes a new
// one whenever something changes; a Plan itself never changes.
type Plan struct {
	Mode Mode
	// HoldUntil ends Hold; after it the fail mode decides.
	HoldUntil time.Time
	// Closed is the fail mode closed.
	Closed bool
	// LAN says that the endpoint in use has the scope lan, so the server knows the
	// private names of this network.
	LAN bool
	// Internal are the group's internalDomains.
	Internal []string
	Links    []platform.Link
	// NAT64 is the prefix of a network without IPv4, else the zero value.
	NAT64 netip.Prefix
	// Superseded is closed when a newer plan is there.
	Superseded <-chan struct{}
}

// Kind is what happens to a query.
type Kind uint8

// The kinds.
const (
	KindLocal    Kind = iota // the name of a steering probe, answered here
	KindServer               // to the owner's server
	KindNetwork              // to the resolvers of Way.Link
	KindHold                 // wait for another plan
	KindStale                // expired answers, else SERVFAIL
	KindNotThere             // NXDOMAIN
	KindNone                 // SERVFAIL: nobody can answer
)

// String returns the word for the trace.
func (k Kind) String() string {
	switch k {
	case KindLocal:
		return "agent"
	case KindServer:
		return "server"
	case KindNetwork:
		return "network"
	case KindHold:
		return "wait"
	case KindStale:
		return "old answers"
	case KindNotThere:
		return "not there"
	default:
		return "nobody"
	}
}

// Way is where one name goes.
type Way struct {
	Kind Kind
	Link platform.Link // for KindNetwork
}

// ProbeZone is the zone of the names with which the agent finds out whether the system
// asks its stub (11.7).
const ProbeZone = "probe.kudurru-agent.internal"

// timeNames are the servers that operating systems get their time from. A wrong clock
// breaks webpki endpoints and the right time needs DNS, so these names go to the
// network while the server is not in use, in a closed group as well. The list is
// compiled in: each entry is a small hole, and the server must not make more.
var timeNames = []string{
	"time.windows.com", "time.apple.com", "time.nist.gov", "pool.ntp.org", "time.cloudflare.com", "time.google.com",
	"ntp.ubuntu.com",
}

// privateNames are the suffixes that mean something only inside one network.
var privateNames = []string{
	"lan", "home", "home.arpa", "internal", "intranet", "private", "corp", "localdomain", "local",
	"10.in-addr.arpa", "168.192.in-addr.arpa", "254.169.in-addr.arpa", "127.in-addr.arpa",
	"c.f.ip6.arpa", "d.f.ip6.arpa", "8.e.f.ip6.arpa", "9.e.f.ip6.arpa", "a.e.f.ip6.arpa", "b.e.f.ip6.arpa",
	"16.172.in-addr.arpa", "17.172.in-addr.arpa", "18.172.in-addr.arpa", "19.172.in-addr.arpa", "20.172.in-addr.arpa",
	"21.172.in-addr.arpa", "22.172.in-addr.arpa", "23.172.in-addr.arpa", "24.172.in-addr.arpa", "25.172.in-addr.arpa",
	"26.172.in-addr.arpa", "27.172.in-addr.arpa", "28.172.in-addr.arpa", "29.172.in-addr.arpa", "30.172.in-addr.arpa",
	"31.172.in-addr.arpa",
}

// under reports whether name is suffix or a name below it, by whole labels.
func under(name, suffix string) bool {
	rest, ok := strings.CutSuffix(name, suffix)
	return ok && (rest == "" || strings.HasSuffix(rest, "."))
}

func underAny(name string, suffixes []string) bool {
	return slices.ContainsFunc(suffixes, func(s string) bool { return s != "" && under(name, s) })
}

func private(name string) bool {
	return name != "" && !strings.Contains(name, ".") || underAny(name, privateNames)
}

// Route decides by the table of 11.4; the first rule that matches wins. name may have a
// final dot and any case.
func (p *Plan) Route(name string) Way {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	first, _, _ := strings.Cut(name, ".")
	wpad := first == "wpad"
	switch {
	case under(name, ProbeZone):
		return Way{Kind: KindLocal}
	case underAny(name, p.Internal):
		if l, ok := p.internalLink(name); ok && (l.Kind == platform.LinkVPN || !wpad) {
			return Way{Kind: KindNetwork, Link: l}
		}
		if !wpad {
			return Way{Kind: KindNone}
		}
	default:
		if l, ok := p.vpnLink(name); ok {
			return Way{Kind: KindNetwork, Link: l}
		}
	}
	switch {
	case wpad:
		// A stranger's network could otherwise name a proxy for the whole machine.
		if p.Mode == ToServer {
			return Way{Kind: KindServer}
		}
		return Way{Kind: KindNotThere}
	case private(name) && !p.LAN && !p.Closed, p.Mode != ToServer && underAny(name, timeNames):
		return p.network()
	}
	return p.byState()
}

func (p *Plan) byState() Way {
	switch p.Mode {
	case ToServer:
		return Way{Kind: KindServer}
	case Hold:
		return Way{Kind: KindHold}
	case ToStale:
		return Way{Kind: KindStale}
	default:
		return p.network()
	}
}

// afterHold is the way when a query has waited long enough: the fail mode.
func (p *Plan) afterHold() Way {
	if p.Closed {
		return Way{Kind: KindStale}
	}
	return p.network()
}

func (p *Plan) network() Way {
	if l, ok := p.DefaultLink(); ok {
		return Way{Kind: KindNetwork, Link: l}
	}
	return Way{Kind: KindNone}
}

// DefaultLink is the link whose DNS servers are the network's DNS: one with a default
// route, a VPN before others, and without one the first link that is no container.
func (p *Plan) DefaultLink() (platform.Link, bool) {
	best, score := platform.Link{}, 0
	for _, l := range p.Links {
		n := 0
		switch {
		case len(l.Resolvers) == 0:
		case l.Default && l.Kind == platform.LinkVPN:
			n = 4
		case l.Default:
			n = 3
		case l.Kind == platform.LinkPhysical:
			n = 2
		case l.Kind == platform.LinkVPN:
			n = 1
		}
		if n > score {
			best, score = l, n
		}
	}
	return best, score > 0
}

// internalLink is rule 2: a VPN that lists the suffix, any VPN, another link that lists
// it, the default link. A hotel can announce the company's suffix too, so the VPN comes
// first.
func (p *Plan) internalLink(name string) (platform.Link, bool) {
	if l, ok := p.vpnLink(name); ok {
		return l, true
	}
	for _, l := range p.Links {
		if l.Kind == platform.LinkVPN && len(l.Resolvers) > 0 {
			return l, true
		}
	}
	if l, ok := longest(p.Links, name, func(platform.Link) bool { return true }); ok {
		return l, true
	}
	return p.DefaultLink()
}

// vpnLink is the VPN link that announced the longest suffix of name. A VPN that claims
// every name does not get them: that is a finding, not a route.
func (p *Plan) vpnLink(name string) (platform.Link, bool) {
	return longest(p.Links, name, func(l platform.Link) bool { return l.Kind == platform.LinkVPN })
}

func longest(links []platform.Link, name string, want func(platform.Link) bool) (platform.Link, bool) {
	best, length := platform.Link{}, 0
	for _, l := range links {
		if len(l.Resolvers) == 0 || !want(l) {
			continue
		}
		for _, s := range l.Suffixes {
			if len(s) > length && under(name, s) {
				best, length = l, len(s)
			}
		}
	}
	return best, length > 0
}

// KeepSuffix are the domains that may stay on the link that announced them, for
// platform.Target: those whose names this plan sends to exactly that link while the
// server is in use. So a network that announces a public suffix as its own does not
// keep it. What is no DNS name is dropped (11.10, rule 5).
func (p *Plan) KeepSuffix() []string {
	active := *p
	active.Mode = ToServer
	keep := []string{}
	for _, l := range p.Links {
		for _, s := range l.Suffixes {
			if !deviceproto.ValidDomain(s) || slices.Contains(keep, s) {
				continue
			}
			if w := active.Route("name." + s); w.Kind == KindNetwork && w.Link.Index == l.Index {
				keep = append(keep, s)
			}
		}
	}
	slices.Sort(keep)
	return keep
}
