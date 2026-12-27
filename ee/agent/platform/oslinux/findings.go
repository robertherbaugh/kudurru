package oslinux

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// The findings of Linux, as sentences for the person at the laptop.

func portBusy(program string) platform.Finding {
	who := "another program"
	if program != "" {
		who = program
	}
	return platform.Finding{
		Code: platform.FindingPort53Busy, Severity: platform.SeverityError, Program: program,
		Message: "The DNS port of this computer is in use by " + who + ", so the agent cannot answer queries.",
		Fix:     "Stop that program, or let it listen on one address only instead of all.",
	}
}

func loopbackBlocked() platform.Finding {
	return platform.Finding{
		Code: platform.FindingLoopbackBlocked, Severity: platform.SeverityError,
		Message: "A packet filter keeps queries from reaching the agent.",
		Fix:     "Allow UDP and TCP to port 53 of addresses that begin with 127.",
	}
}

func fight(program string) platform.Finding {
	who := "Another program"
	if program != "" {
		who = program
	}
	return platform.Finding{
		Code: platform.FindingResolvconfFight, Severity: platform.SeverityError, Program: program,
		Message: who + " keeps rewriting /etc/resolv.conf.",
		Fix:     "Tell it to leave that file alone, or end one of the two programs.",
	}
}

func networkdDomains(links []string) platform.Finding {
	return platform.Finding{
		Code: platform.FindingNetworkdDomains, Severity: platform.SeverityWarning, Program: "systemd-networkd",
		Message: "systemd-networkd sends the names of some domains to the network's DNS (" + strings.Join(links, ", ") + ").",
		Fix:     "In the .network file of this link, set UseDomains=no in [DHCPv4] and [DHCPv6] and remove Domains=, then run \"networkctl reload\".",
	}
}

func networkdHolds() platform.Finding {
	return platform.Finding{
		Code: platform.FindingNetworkdDomains, Severity: platform.SeverityWarning, Program: "systemd-networkd",
		Message: "systemd-networkd holds the link of the agent (" + linkName + "), so programs that ask systemd-resolved directly are not protected.",
		Fix:     "Run \"networkctl reload\". If that does not help, exclude " + linkName + " in the [Match] section of your .network files.",
	}
}

func resolvedCatchall() platform.Finding {
	return platform.Finding{
		Code: platform.FindingResolvedCatchall, Severity: platform.SeverityWarning, Program: "systemd-resolved",
		Message: "The settings of systemd-resolved send every name to servers of their own as well.",
		Fix:     "Remove \"~.\" from Domains= in /etc/systemd/resolved.conf and its folder resolved.conf.d, then restart systemd-resolved.",
	}
}

func tunnelMissing() platform.Finding {
	return platform.Finding{
		Code: platform.FindingTunnelMissing, Severity: platform.SeverityWarning,
		Message: "This computer has no /dev/net/tun, so programs that ask systemd-resolved directly are not protected.",
		Fix:     "Load the kernel module \"tun\".",
	}
}

func opensInCrash() platform.Finding {
	return platform.Finding{
		Code: platform.FindingOpensInCrash, Severity: platform.SeverityWarning,
		Message: "Should the agent crash, the network's DNS answers for the second until it runs again.",
		Fix:     "Load the kernel module \"dummy\".",
	}
}

func strictUnavailable() platform.Finding {
	return platform.Finding{
		Code: platform.FindingStrictUnavailable, Severity: platform.SeverityWarning,
		Message: "Other programs can still ask other DNS servers, because the packet filter cannot be set.",
		Fix:     "Install the package \"nftables\".",
	}
}

func vpnCatchall(link string) platform.Finding {
	return platform.Finding{
		Code: platform.FindingVPNCatchall, Severity: platform.SeverityInfo,
		Message: "A VPN (" + link + ") wants to answer every name. Your server is used all the same.",
	}
}

func containers() platform.Finding {
	return platform.Finding{
		Code: platform.FindingContainers, Severity: platform.SeverityInfo,
		Message: "Containers and virtual machines on this computer use the network's DNS and not your server.",
	}
}

// containerLinks are the names of bridges that belong to containers and virtual machines.
var containerLinks = []string{"docker", "br-", "podman", "cni", "virbr", "lxdbr", "lxcbr", "incusbr", "waydroid", "vmnet", "vboxnet"}

func hasContainers(links []kernelLink) bool {
	return slices.ContainsFunc(links, func(l kernelLink) bool {
		return slices.ContainsFunc(containerLinks, func(p string) bool { return strings.HasPrefix(l.name, p) })
	})
}

var nativeIsLittle = binary.NativeEndian.Uint16([]byte{1, 0}) == 1

// socketsOn53 reads /proc/net/udp or tcp and returns the inodes of sockets that hold port 53
// of all addresses or of one of at.
func socketsOn53(table string, at []netip.Addr) []string {
	var out []string
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) < 10 {
			continue
		}
		host, port, ok := strings.Cut(f[1], ":")
		if n, err := strconv.ParseUint(port, 16, 16); !ok || err != nil || n != dnsPort {
			continue
		}
		raw, err := hex.DecodeString(host)
		if err != nil || len(raw)%4 != 0 {
			continue
		}
		for i := 0; i < len(raw); i += 4 { // each group is in the order of the machine
			if nativeIsLittle {
				slices.Reverse(raw[i : i+4])
			}
		}
		a, ok := netip.AddrFromSlice(raw)
		if ok && f[9] != "0" && (a.Unmap().IsUnspecified() || a.IsUnspecified() || slices.Contains(at, a.Unmap())) {
			out = append(out, f[9])
		}
	}
	return out
}
