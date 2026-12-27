package oslinux

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// stubAddresses are the addresses that the core tries (11.4).
var stubAddresses = []netip.Addr{
	netip.MustParseAddr("127.0.0.55"), netip.MustParseAddr("127.0.0.56"), netip.MustParseAddr("127.0.0.57"), netip.MustParseAddr("127.53.0.55"),
}

const askLimit = 500 * time.Millisecond

// Findings implements platform.OS.
func (o *OS) Findings(ctx context.Context) []platform.Finding {
	var out []platform.Finding
	o.mu.Lock()
	s := o.steering
	stub := o.stub()
	o.mu.Unlock()
	switch {
	case stub.IsValid():
		if !answers(ctx, stub) {
			out = append(out, loopbackBlocked())
		}
	case !o.free(ctx):
		out = append(out, portBusy(holder()))
	}
	if s.fighting {
		out = append(out, fight(s.fighter))
	}
	if s.held {
		out = append(out, networkdHolds())
	}
	if len(s.networkd) > 0 {
		out = append(out, networkdDomains(s.networkd))
	}
	if s.noTunnel {
		out = append(out, tunnelMissing())
	}
	if s.noLasting {
		out = append(out, opensInCrash())
	}
	if s.noFilter {
		out = append(out, strictUnavailable())
	}
	now, err := o.look(ctx)
	if err != nil {
		o.log.Warn("the network cannot be read", "error", err)
		return out
	}
	if slices.ContainsFunc(now.announced[0].domains, func(d domain) bool { return d.Name == "" }) {
		out = append(out, resolvedCatchall())
	}
	for _, l := range o.network(now).Links {
		if l.Kind == platform.LinkVPN && slices.Contains(l.Suffixes, "") {
			out = append(out, vpnCatchall(l.Name))
			break
		}
	}
	if hasContainers(now.kernel.links) {
		out = append(out, containers())
	}
	return out
}

// answers asks the stub a name of its own as any program would, without the mark that lets
// the agent through a packet filter.
func answers(ctx context.Context, stub netip.AddrPort) bool {
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	q := new(dns.Msg)
	q.SetQuestion("doctor.probe.kudurru-agent.internal.", dns.TypeA)
	_, _, err := new(dns.Client).ExchangeContext(ctx, q, stub.String())
	return err == nil
}

// free reports whether the core finds an address for its stub, or already has one.
func (o *OS) free(ctx context.Context) bool {
	for _, a := range stubAddresses {
		pc, l, err := platform.ListenLoopback(ctx, new(net.ListenConfig), netip.AddrPortFrom(a, dnsPort))
		if err == nil {
			_ = pc.Close()
			_ = l.Close()
			return true
		}
	}
	return false
}

// holder names the program that has port 53, as far as this process may know: the kernel
// shows the files of other users only to a process with more rights than the agent keeps.
func holder() string {
	var inodes []string
	for _, table := range []string{"udp", "udp6", "tcp", "tcp6"} {
		b, _ := os.ReadFile("/proc/net/" + table) //nolint:gosec // G304: fixed names
		inodes = append(inodes, socketsOn53(string(b), stubAddresses)...)
	}
	pids, _ := filepath.Glob("/proc/[0-9]*")
	known := ""
	for _, dir := range pids {
		if pid, err := strconv.Atoi(filepath.Base(dir)); err != nil || pid == os.Getpid() {
			continue
		}
		b, _ := os.ReadFile(dir + "/comm") //nolint:gosec // G304: of a process
		comm := strings.TrimSpace(string(b))
		if name := resolvers[comm]; name != "" && known == "" {
			known = name
		}
		files, _ := os.ReadDir(dir + "/fd")
		for _, f := range files {
			to, _ := os.Readlink(dir + "/fd/" + f.Name())
			if inode, ok := strings.CutPrefix(to, "socket:["); ok && slices.Contains(inodes, strings.TrimSuffix(inode, "]")) {
				if name := resolvers[comm]; name != "" {
					return name
				}
				return comm
			}
		}
	}
	return known
}

// resolvers are the programs that usually hold port 53, by the name of their process and
// as people know them.
var resolvers = map[string]string{
	"dnsmasq": "dnsmasq", "unbound": "Unbound", "named": "BIND", "kudurru": "kudurru", "coredns": "CoreDNS", "AdGuardHome": "AdGuard Home",
	"pihole-FTL": "Pi-hole", "stubby": "Stubby", "dnscrypt-proxy": "dnscrypt-proxy", "nextdns": "NextDNS", "cloudflared": "cloudflared",
	"blocky": "Blocky", "pdns_recursor": "PowerDNS Recursor", "kresd": "Knot Resolver", "smartdns": "SmartDNS", "technitium": "Technitium",
}
