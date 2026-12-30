package osdarwin

import (
	"context"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The programs of macOS that the agent runs, by absolute path (11.10, rule 4 of
// dev-docs/device-agent.md). There is no other one, and no shell.
const (
	networksetup = "/usr/sbin/networksetup"
	ipconfig     = "/usr/sbin/ipconfig"
	scutil       = "/usr/sbin/scutil"
	routeProgram = "/sbin/route"
	arp          = "/usr/sbin/arp"
	ndp          = "/usr/sbin/ndp"
	ioreg        = "/usr/sbin/ioreg"
	lsof         = "/usr/sbin/lsof"
	dscacheutil  = "/usr/bin/dscacheutil"
	killall      = "/usr/bin/killall"
	launchctl    = "/bin/launchctl"
)

// runner starts one of these programs and returns what it wrote to its standard output.
// run_darwin.go has the real one, the tests have a Mac in memory.
type runner func(ctx context.Context, program string, args ...string) (string, error)

// service is one network service of the present location, such as "Wi-Fi".
type service struct {
	Name, Device string
	Off          bool
}

var (
	serviceLine = regexp.MustCompile(`^\((\d+|\*)\) (.+)$`)
	portLine    = regexp.MustCompile(`^\(Hardware Port: .*, Device: ([A-Za-z0-9._-]*)\)$`)
)

// parseServices reads "networksetup -listnetworkserviceorder": two lines for each service.
func parseServices(text string) []service {
	var out []service
	name, off := "", false
	for _, l := range lines(text) {
		if m := portLine.FindStringSubmatch(l); m != nil && name != "" {
			out = append(out, service{Name: name, Device: m[1], Off: off})
			name = ""
		} else if m := serviceLine.FindStringSubmatch(l); m != nil {
			name, off = m[2], m[1] == "*"
		}
	}
	return out
}

func lines(text string) []string {
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
}

// parseServers reads "networksetup -getdnsservers": one address on each line, or a
// sentence that says that there is none.
func parseServers(text string) []string {
	var out []string
	for _, l := range lines(text) {
		if a, err := netip.ParseAddr(strings.TrimSpace(l)); err == nil {
			out = append(out, a.String())
		}
	}
	return out
}

// lease is what a DHCP server has said.
type lease struct {
	Server    netip.Addr
	Resolvers []netip.Addr
	Suffixes  []string
	V6Server  string // the DUID of the DHCPv6 server, for a network without DHCPv4
}

// parseLease reads "ipconfig getpacket": lines such as
//
//	domain_name_server (ip_mult): {192.168.1.1, 192.168.1.2}
func parseLease(text string) lease {
	var out lease
	for _, l := range lines(text) {
		key, value, ok := strings.Cut(l, ": ")
		if !ok {
			continue
		}
		key, _, _ = strings.Cut(key, " ")
		var fields []string
		for f := range strings.SplitSeq(strings.Trim(value, "{} "), ",") {
			fields = append(fields, strings.TrimSpace(f))
		}
		switch strings.TrimSpace(key) {
		case "server_identifier":
			if len(fields) == 1 {
				out.Server, _ = netip.ParseAddr(fields[0])
			}
		case "domain_name_server":
			for _, f := range fields {
				if a, err := netip.ParseAddr(f); err == nil && usable(a) {
					out.Resolvers = append(out.Resolvers, a)
				}
			}
		case "domain_name", "domain_search":
			out.Suffixes = domains(out.Suffixes, fields)
		}
	}
	return out
}

// parseV6Servers reads the DNS servers of an IPv6 network from "ipconfig getv6packet"
// (DHCPv6) or "ipconfig getra" (the RDNSS option of a router advertisement):
//
//	DNS_SERVERS (23) Length 16: fe80::98e8:59ff:fe06:6464
//	rdnss option (25), length 24 (3):  lifetime 270s, addr: fe80::98e8:59ff:fe06:6464
//
// macOS keeps these in its own configuration, where a server entered by hand hides them;
// while the agent is steered that server is the stub. An option with lifetime 0 takes
// its servers back.
func parseV6Servers(text string) []netip.Addr {
	var out []netip.Addr
	for _, l := range lines(text) {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "DNS_SERVERS ") && !strings.HasPrefix(l, "rdnss option ") || strings.Contains(l, "lifetime 0s") {
			continue
		}
		_, value, _ := strings.Cut(l, ": ")
		for _, f := range strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == ',' }) {
			if a, err := netip.ParseAddr(f); err == nil && a.Is6() && !a.Is4In6() && usable(a) && !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// parseV6Server reads the DUID of the DHCPv6 server from "ipconfig getv6packet":
//
//	SERVERID (2) Length 14: DUID LLT HW 1 Time 851802479 Addr fa:c8:a5:b6:b5:86
func parseV6Server(text string) string {
	for _, l := range lines(text) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "SERVERID "); ok {
			if _, value, ok := strings.Cut(rest, ": "); ok {
				return strings.ToLower(strings.Join(strings.Fields(value), " "))
			}
		}
	}
	return ""
}

// domains adds the ones that parse (11.10, rule 5), in lower case.
func domains(to, from []string) []string {
	for _, s := range from {
		s = strings.ToLower(strings.Trim(s, ". "))
		if deviceproto.ValidDomain(s) && !slices.Contains(to, s) {
			to = append(to, s)
		}
	}
	return to
}

// usable drops what is no DNS server of the network, such as the stub itself.
func usable(a netip.Addr) bool {
	return a.IsValid() && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLoopback()
}

// resolver is an entry of the system's own DNS configuration.
type resolver struct {
	Domain  string // it is asked only for this domain
	Servers []netip.Addr
	Index   int
	Device  string
	Scoped  bool // only for programs that bind to the interface
}

var (
	indexLine  = regexp.MustCompile(`^if_index : (\d+) \(([A-Za-z0-9._-]+)\)$`)
	serverLine = regexp.MustCompile(`^nameserver\[\d+\] : (\S+)$`)
	spaces     = regexp.MustCompile(`\s+`)
)

// parseResolvers reads "scutil --dns".
func parseResolvers(text string) []resolver {
	var out []resolver
	var now *resolver
	scoped, multicast := false, false
	end := func() {
		if now != nil && !multicast {
			out = append(out, *now)
		}
		now, multicast = nil, false
	}
	for _, l := range lines(text) {
		l = spaces.ReplaceAllString(strings.TrimSpace(l), " ")
		switch {
		case strings.HasPrefix(l, "DNS configuration"):
			end()
			scoped = strings.Contains(l, "scoped")
		case strings.HasPrefix(l, "resolver #"):
			end()
			now = &resolver{Scoped: scoped}
		case now == nil:
		case strings.HasPrefix(l, "domain : "):
			if d := domains(nil, []string{strings.TrimPrefix(l, "domain : ")}); len(d) == 1 {
				now.Domain = d[0]
			} else {
				multicast = true // not a name, so the entry is worthless
			}
		case strings.HasPrefix(l, "options : ") && strings.Contains(l, "mdns"):
			multicast = true
		default:
			if m := indexLine.FindStringSubmatch(l); m != nil {
				now.Index, _ = strconv.Atoi(m[1])
				now.Device = m[2]
			} else if m := serverLine.FindStringSubmatch(l); m != nil {
				if a, err := netip.ParseAddr(m[1]); err == nil && usable(a) {
					now.Servers = append(now.Servers, a)
				}
			}
		}
	}
	end()
	return out
}

// way is the default route.
type way struct {
	Gateway netip.Addr
	Device  string
}

// parseRoute reads "route -n get default".
func parseRoute(text string) way {
	var out way
	for _, l := range lines(text) {
		key, value, _ := strings.Cut(strings.TrimSpace(l), ": ")
		switch key {
		case "gateway":
			out.Gateway, _ = netip.ParseAddr(value)
		case "interface":
			out.Device = value
		}
	}
	return out
}

var hardwareAddress = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,2}:){5}[0-9a-f]{1,2}\b`)

// parseHardware finds the hardware address in the output of arp or ndp.
func parseHardware(text string) string { return strings.ToLower(hardwareAddress.FindString(text)) }

var platformUUID = regexp.MustCompile(`"IOPlatformUUID" = "([0-9A-Fa-f-]{36})"`)

// parseMachineID reads "ioreg -rd1 -c IOPlatformExpertDevice".
func parseMachineID(text string) string {
	if m := platformUUID.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// parseHolders reads "lsof -F pcn": who has a port. Each process begins with a line for
// its number, its name follows.
func parseHolders(text, self string) []string {
	var out []string
	mine := false
	for _, l := range lines(text) {
		if l == "" {
			continue
		}
		switch l[0] {
		case 'p':
			mine = l[1:] == self
		case 'c':
			if name := l[1:]; !mine && name != "" && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}
