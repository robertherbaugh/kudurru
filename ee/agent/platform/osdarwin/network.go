package osdarwin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// card is a network interface of the system that is up and has an address.
type card struct {
	Index int
	Name  string // "en0"
}

// kind classifies an interface by its name, which macOS and the drivers of VPNs choose by
// what it is. ok is false for the ones that are no links: loopback, AirDrop, and the
// tunnels of macOS itself, which only count when they have DNS servers or the default
// route.
func kind(name string) (k platform.LinkKind, ok bool) {
	is := func(prefixes ...string) bool {
		return slices.ContainsFunc(prefixes, func(p string) bool {
			rest, found := strings.CutPrefix(name, p)
			return found && strings.Trim(rest, "0123456789") == ""
		})
	}
	switch {
	case is("utun", "ppp", "ipsec", "tun", "tap", "wg", "feth"):
		return platform.LinkVPN, true
	case is("bridge", "vmnet", "vnic", "vboxnet", "ap"):
		return platform.LinkVirtual, true
	case is("en", "pdp_ip"):
		return platform.LinkPhysical, true
	default:
		return 0, false
	}
}

// facts is what the programs of macOS say about the network.
type facts struct {
	Cards     []card
	Services  []service
	Manual    map[string][]string // by service: servers that its owner has entered
	Leases    map[string]lease    // by interface
	Resolvers []resolver
	Way       way
}

// links makes what the core sees of the network. While the Mac is steered its own DNS
// configuration names the stub, so the servers of a physical link come from its lease; a
// VPN keeps its own.
func (f facts) links() []platform.Link {
	var out []platform.Link
	for _, c := range f.Cards {
		k, ok := kind(c.Name)
		if !ok {
			continue
		}
		l := platform.Link{Index: c.Index, Name: c.Name, Kind: k, Default: c.Name == f.Way.Device}
		add := func(a netip.Addr) {
			// scutil writes a zone and ipconfig none: the link is the zone (system.Dial).
			a = a.WithZone("")
			if at := netip.AddrPortFrom(a, 53); usable(a) && !slices.Contains(l.Resolvers, at) {
				l.Resolvers = append(l.Resolvers, at)
			}
		}
		if s := slices.IndexFunc(f.Services, func(s service) bool { return s.Device == c.Name && !s.Off }); s >= 0 {
			for _, m := range f.Manual[f.Services[s].Name] {
				if a, err := netip.ParseAddr(m); err == nil {
					add(a)
				}
			}
		}
		lease := f.Leases[c.Name]
		if len(l.Resolvers) == 0 {
			for _, a := range lease.Resolvers {
				add(a)
			}
		}
		l.Suffixes = domains(l.Suffixes, lease.Suffixes)
		for _, r := range f.Resolvers {
			if r.Device != c.Name {
				continue
			}
			if k == platform.LinkVPN || len(lease.Resolvers) == 0 {
				for _, a := range r.Servers {
					add(a)
				}
			}
			if r.Domain != "" {
				l.Suffixes = domains(l.Suffixes, []string{r.Domain})
			}
		}
		if k == platform.LinkVPN && !l.Default && len(l.Resolvers) == 0 {
			continue // a tunnel of macOS itself
		}
		out = append(out, l)
	}
	return out
}

// id tells networks apart (platform.Network.ID). It is empty while there is no way out.
func (f facts) id(hardware string) string {
	if f.Way.Device == "" {
		return ""
	}
	gateway, server := "", ""
	if f.Way.Gateway.IsValid() {
		gateway = f.Way.Gateway.WithZone("").String()
	} else {
		gateway = f.Way.Device
	}
	if s := f.Leases[f.Way.Device]; s.Server.IsValid() {
		server = s.Server.String()
	} else if s.V6Server != "" {
		server = "dhcpv6 " + s.V6Server
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%s", gateway, hardware, server))
	return hex.EncodeToString(sum[:16])
}

// look asks all programs.
func look(ctx context.Context, run runner, t *table, cards []card) (platform.Network, error) {
	f := facts{Cards: cards, Leases: map[string]lease{}}
	var err error
	if f.Services, f.Manual, err = t.manual(ctx); err != nil {
		return platform.Network{}, err
	}
	text, err := run(ctx, scutil, "--dns")
	if err != nil {
		return platform.Network{}, fmt.Errorf("the DNS configuration cannot be read: %w", err)
	}
	f.Resolvers = parseResolvers(text)
	// From here on an error means that there is nothing to read: no lease, no route.
	for _, c := range cards {
		if k, ok := kind(c.Name); ok && k == platform.LinkPhysical {
			var l lease
			if text, err := run(ctx, ipconfig, "getpacket", c.Name); err == nil {
				l = parseLease(text)
			}
			// An IPv6 network names its servers by DHCPv6 or in its router advertisements;
			// one without IPv4 has no other way.
			for _, program := range []string{"getv6packet", "getra"} {
				if text, err := run(ctx, ipconfig, program, c.Name); err == nil {
					if program == "getv6packet" {
						l.V6Server = parseV6Server(text)
					}
					for _, a := range parseV6Servers(text) {
						if !slices.Contains(l.Resolvers, a) {
							l.Resolvers = append(l.Resolvers, a)
						}
					}
				}
			}
			f.Leases[c.Name] = l
		}
	}
	if text, err := run(ctx, routeProgram, "-n", "get", "default"); err == nil {
		f.Way = parseRoute(text)
	}
	// Behind the translator of an IPv6-only network the IPv4 gateway is the same everywhere
	// and has no hardware address; the IPv6 router tells the networks apart.
	if f.Way.Device == "" || platform.CLAT(f.Way.Gateway) {
		if text, err := run(ctx, routeProgram, "-n", "get", "-inet6", "default"); err == nil {
			if v6 := parseRoute(text); v6.Device != "" && (f.Way.Device == "" || v6.Gateway.IsValid()) {
				f.Way = v6
			}
		}
	}
	hardware := ""
	if g := f.Way.Gateway; g.IsValid() {
		program := arp
		if g.Is6() {
			program = ndp
		}
		if text, err := run(ctx, program, "-n", g.String()); err == nil {
			hardware = parseHardware(text)
		}
	}
	return platform.Network{ID: f.id(hardware), Links: f.links()}, nil
}

// slept reports whether the machine was asleep between two looks at the clock: the time
// of day went on and the clock of the processor did not.
func slept(day, processor time.Duration) bool { return day-processor > 10*time.Second }
