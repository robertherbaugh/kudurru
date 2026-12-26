// Package oslinux is the adapter for Linux (dev-docs/device-agent.md 13). Files that need the
// system end in _linux.go; what can be tested everywhere does not.
//
// It steers in two ways, and in both at once when programs need that:
//
//   - With systemd-resolved, over a TUN link of its own that has the stub as its DNS server
//     and every name as its domain. The process holds the link, so the kernel takes it away
//     when the process ends, however it ends, and the network's DNS works in that moment.
//   - By owning /etc/resolv.conf, where that file is not the one of systemd-resolved.
//
// Every value that somebody else wrote (a DHCP server, a VPN, another program) is parsed as
// an address or a DNS name before it goes anywhere (11.10, rule 5).
package oslinux
