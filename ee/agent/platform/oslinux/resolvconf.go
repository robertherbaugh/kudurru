package oslinux

import (
	"bytes"
	"net/netip"
	"slices"
	"strings"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Limits of the resolver of the C library.
const (
	searchAtMost = 6
	searchLength = 256
	maxResolv    = 64 << 10 // of a file that is read
)

// marker is the first line of every /etc/resolv.conf that the agent writes. A file without
// it belongs to somebody else. restore-dns.sh looks for the same line.
const marker = "# Written by the Kudurru Agent, which puts the original back when it stops.\n"

// resolvFile is what a resolv.conf says.
type resolvFile struct {
	servers []netip.AddrPort
	search  []string
	// writer is the program that names itself in a comment, as its user knows it.
	writer string
}

// ours reports whether the agent wrote this content.
func ours(content []byte) bool { return bytes.HasPrefix(content, []byte(marker)) }

// parseResolv reads a resolv.conf. What does not parse is dropped, and so are the
// addresses of stub, which are the agent's own.
func parseResolv(content []byte, stub netip.AddrPort) resolvFile {
	var f resolvFile
	for line := range strings.Lines(string(content[:min(len(content), maxResolv)])) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			if f.writer == "" {
				f.writer = writerOf(line)
			}
			continue
		}
		words := strings.Fields(line)
		if len(words) < 2 {
			continue
		}
		switch words[0] {
		case "nameserver":
			if a, ok := parseServer(words[1]); ok && a != stub && !slices.Contains(f.servers, a) {
				f.servers = append(f.servers, a)
			}
		case "search", "domain": // the last one wins
			f.search = nil
			for _, w := range words[1:] {
				if d, ok := parseDomain(w); ok && d != "" && !slices.Contains(f.search, d) {
					f.search = append(f.search, d)
				}
			}
		}
	}
	return f
}

// writers are programs that name themselves in the files they write.
var writers = [][2]string{
	{"networkmanager", "NetworkManager"}, {"resolvconf", "resolvconf"}, {"dhclient", "dhclient"}, {"dhcpcd", "dhcpcd"},
	{"systemd-resolved", "systemd-resolved"}, {"connman", "ConnMan"}, {"tailscale", "Tailscale"}, {"openvpn", "OpenVPN"},
	{"vpnc", "vpnc"}, {"openconnect", "OpenConnect"}, {"wicked", "wicked"}, {"netconfig", "netconfig"}, {"mullvad", "Mullvad VPN"},
	{"expressvpn", "ExpressVPN"}, {"wsl", "WSL"}, {"docker", "Docker"}, {"podman", "Podman"},
}

func writerOf(comment string) string {
	comment = strings.ToLower(comment)
	for _, w := range writers {
		if strings.Contains(comment, w[0]) {
			return w[1]
		}
	}
	return ""
}

// parseServer reads the address of a DNS server. The port is 53 when there is none.
func parseServer(s string) (netip.AddrPort, bool) {
	a, err := netip.ParseAddr(s)
	if err != nil {
		p, err := netip.ParseAddrPort(s)
		if err != nil || p.Port() == 0 {
			return netip.AddrPort{}, false
		}
		return netip.AddrPortFrom(p.Addr().Unmap(), p.Port()), usable(p.Addr())
	}
	return netip.AddrPortFrom(a.Unmap(), dnsPort), usable(a)
}

func usable(a netip.Addr) bool { return a.IsValid() && !a.IsUnspecified() && !a.IsMulticast() }

const dnsPort = 53

// parseDomain reads a domain that a link announces, in lower case and without the last
// dot; "" stands for every name.
func parseDomain(s string) (string, bool) {
	if s == "." {
		return "", true
	}
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	return s, deviceproto.ValidDomain(s)
}

// ourResolv is the content that steers the programs to the stub. The search list stays, or
// the short names of a network would stop working.
func ourResolv(stub netip.AddrPort, search []string) []byte {
	var b strings.Builder
	b.WriteString(marker)
	b.WriteString("nameserver " + stub.Addr().String() + "\noptions edns0 trust-ad\n")
	line := ""
	n := 0
	for _, d := range search {
		if !deviceproto.ValidDomain(d) || n == searchAtMost || len(line)+1+len(d) > searchLength {
			continue
		}
		line += " " + d
		n++
	}
	if line != "" {
		b.WriteString("search" + line + "\n")
	}
	return []byte(b.String())
}
