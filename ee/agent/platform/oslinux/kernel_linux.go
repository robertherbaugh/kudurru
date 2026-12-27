package oslinux

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// kernel asks the kernel for links, addresses, routes and neighbors.
func kernel() (kernelState, error) {
	var k kernelState
	for _, what := range []int{unix.RTM_GETLINK, unix.RTM_GETADDR, unix.RTM_GETROUTE, unix.RTM_GETNEIGH} {
		b, err := syscall.NetlinkRIB(what, unix.AF_UNSPEC)
		if err != nil {
			return kernelState{}, os.NewSyscallError("netlink", err)
		}
		for _, m := range messages(b) {
			k.add(m)
		}
	}
	return k, nil
}

// meet makes the kernel ask for the hardware address of a gateway, which it does not know
// yet on a network that is a moment old. One empty datagram to the port "discard" does it.
func meet(ctx context.Context, link string, addr netip.Addr) {
	if addr.Is6() && addr.IsLinkLocalUnicast() {
		addr = addr.WithZone(link)
	}
	c, err := (&net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
		return control(raw, func(fd int) error { return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK, mark) })
	}}).DialContext(ctx, "udp", netip.AddrPortFrom(addr, 9).String())
	if err != nil {
		return
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write(nil); err != nil {
		return
	}
	t := time.NewTimer(150 * time.Millisecond) // a gateway is one hop away
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// control runs f on a socket.
func control(raw syscall.RawConn, f func(fd int) error) error {
	var inner error
	err := raw.Control(func(fd uintptr) { inner = f(int(fd)) }) //nolint:gosec // G115: a file descriptor
	return errors.Join(err, inner)
}

// Multicast groups of the kernel.
const (
	groupsRoute  = unix.RTMGRP_LINK | unix.RTMGRP_IPV4_IFADDR | unix.RTMGRP_IPV6_IFADDR | unix.RTMGRP_IPV4_ROUTE | unix.RTMGRP_IPV6_ROUTE
	groupsFilter = 1 << (unix.NFNLGRP_NFTABLES - 1)
)

// listenKernel opens a socket that gets the messages of the groups.
func listenKernel(protocol int, groups uint32) (*os.File, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, protocol)
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: groups}); err != nil {
		return nil, errors.Join(os.NewSyscallError("bind", err), unix.Close(fd))
	}
	return os.NewFile(uintptr(fd), "netlink"), nil //nolint:gosec // G115: a file descriptor
}

// follow calls f with every message of the socket until it is closed. f(nil) stands for
// messages that were lost because there were too many.
func follow(s *os.File, f func(m []nlMessage)) error {
	buf := make([]byte, 64<<10)
	for {
		n, err := s.Read(buf)
		switch {
		case errors.Is(err, unix.ENOBUFS):
			f(nil)
		case err != nil:
			return err
		default:
			f(messages(buf[:n]))
		}
	}
}

// concernsOnly reports whether all messages are about the link with this index: what the
// agent does to its own link is no news.
func concernsOnly(list []nlMessage, index int) bool {
	if index == 0 || len(list) == 0 {
		return false
	}
	for _, m := range list {
		at := 0
		switch m.kind {
		case unix.RTM_NEWLINK, unix.RTM_NEWADDR, unix.RTM_DELADDR: // a removal of the link is news
			if len(m.body) >= 8 {
				at = int(binary.NativeEndian.Uint32(m.body[4:]))
			}
		case unix.RTM_NEWROUTE, unix.RTM_DELROUTE:
			attributes(m.body, 12, func(kind uint16, v []byte) {
				if kind == rtaOif {
					at = number(v)
				}
			})
		}
		if at != index {
			return false
		}
	}
	return true
}

// tunnel is the agent's own link. An open group has a TUN link, which is there only as long
// as its file is open. A closed group has a dummy link: it stays when the process has gone,
// so that no name reaches the network's DNS before the agent runs again. A TUN link cannot do
// that, because without a process it has no carrier and systemd-resolved leaves it out.
type tunnel struct {
	index   int
	lasting bool
	// Only a TUN link has these: end closes its file, and gone is closed when it does not
	// work any more.
	end  func()
	gone chan struct{}
}

var (
	errNoTunnel  = errors.New("this system has no /dev/net/tun")
	errNoLasting = errors.New("this kernel has no driver \"dummy\" for a link that stays")
)

// tunnelAddress makes systemd-resolved use the link. Nothing is ever sent to it.
var tunnelAddress = netip.MustParseAddr("169.254.53.53")

// openLink makes the agent's own link.
func openLink(lasting bool) (*tunnel, error) {
	if lasting {
		return makeLasting()
	}
	if err := dropLink(); err != nil {
		return nil, err
	}
	return openTunnel()
}

func openTunnel() (_ *tunnel, err error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.Join(errNoTunnel, os.NewSyscallError("open", err))
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, unix.Close(fd))
		}
	}()
	r, err := unix.NewIfreq(linkName)
	if err != nil {
		return nil, err
	}
	r.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, r); err != nil {
		return nil, errors.Join(errNoTunnel, os.NewSyscallError("TUNSETIFF", err))
	}
	if err := bringUp(r); err != nil {
		return nil, err
	}
	i, err := net.InterfaceByName(linkName)
	if err != nil {
		return nil, err
	}
	// Only now: the poller of Go does not wake for a file that had no link when it met it.
	f, gone := os.NewFile(uintptr(fd), linkName), make(chan struct{}) //nolint:gosec // G115: a file descriptor
	go drop(f, gone)
	return &tunnel{index: i.Index, gone: gone, end: func() { _ = f.Close(); <-gone }}, nil
}

// drop reads what programs send to every link, such as multicast, and forgets it.
func drop(f *os.File, gone chan<- struct{}) {
	defer close(gone)
	buf := make([]byte, 2048)
	for {
		if _, err := f.Read(buf); err != nil {
			return
		}
	}
}

const lastingKind = "dummy"

// makeLasting makes the link of a closed group, or takes the one that a process before this
// one left.
func makeLasting() (*tunnel, error) {
	l, found, err := lastingLink()
	if err != nil {
		return nil, err
	}
	if !found {
		body := make([]byte, 16) // ifinfomsg
		body = attribute(body, iflaIfname, []byte(linkName+"\x00"))
		body = attribute(body, iflaLinkInfo, attribute(nil, iflaInfoKind, []byte(lastingKind)))
		switch err := request(unix.RTM_NEWLINK, unix.NLM_F_CREATE|unix.NLM_F_EXCL, body); {
		case errors.Is(err, unix.EOPNOTSUPP):
			return nil, errNoLasting
		case err != nil:
			return nil, os.NewSyscallError("the link "+linkName, err)
		}
		if l, found, err = lastingLink(); err != nil || !found {
			return nil, errors.Join(errors.New("the link "+linkName+" went away at once"), err)
		}
	}
	r, err := unix.NewIfreq(linkName)
	if err != nil {
		return nil, err
	}
	if err := bringUp(r); err != nil {
		return nil, err
	}
	return &tunnel{index: l.index, lasting: true}, nil
}

func lastingLink() (kernelLink, bool, error) {
	k, err := kernel()
	if err != nil {
		return kernelLink{}, false, err
	}
	for _, l := range k.links {
		if l.name == linkName && l.kind == lastingKind {
			return l, true, nil
		}
	}
	return kernelLink{}, false, nil
}

// dropLink removes the link that a closed group left.
func dropLink() error {
	l, found, err := lastingLink()
	if err != nil || !found {
		return err
	}
	body := make([]byte, 16)
	binary.NativeEndian.PutUint32(body[4:], uint32(l.index)) //nolint:gosec // G115: the index of a link has 31 bits
	if err := request(unix.RTM_DELLINK, 0, body); err != nil && !errors.Is(err, unix.ENODEV) {
		return os.NewSyscallError("the link "+linkName, err)
	}
	return nil
}

// attribute appends one attribute of a netlink message to b.
func attribute(b []byte, kind uint16, value []byte) []byte {
	b = binary.NativeEndian.AppendUint16(b, uint16(4+len(value))) //nolint:gosec // G115: names of a few bytes
	b = binary.NativeEndian.AppendUint16(b, kind)
	b = append(b, value...)
	return append(b, make([]byte, align(len(value))-len(value))...)
}

// request sends one request to the routing socket and returns the error of the kernel.
func request(kind, flags uint16, body []byte) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 5}); err != nil {
		return err
	}
	m := binary.NativeEndian.AppendUint32(nil, uint32(16+len(body))) //nolint:gosec // G115: a small message
	m = binary.NativeEndian.AppendUint16(m, kind)
	m = binary.NativeEndian.AppendUint16(m, flags|unix.NLM_F_REQUEST|unix.NLM_F_ACK)
	m = append(m, make([]byte, 8)...) // sequence and port
	if err := unix.Sendto(fd, append(m, body...), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	answer := make([]byte, 4096)
	n, _, err := unix.Recvfrom(fd, answer, 0)
	if err != nil {
		return err
	}
	if n < 20 || binary.NativeEndian.Uint16(answer[4:]) != nlmsgError {
		return unix.EBADMSG
	}
	if code := int32(binary.NativeEndian.Uint32(answer[16:])); code != 0 { //nolint:gosec // G115: the kernel's int
		return unix.Errno(-code) //nolint:gosec // G115: an errno
	}
	return nil
}

// bringUp gives the link its address and turns it on.
func bringUp(r *unix.Ifreq) error {
	s, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return os.NewSyscallError("socket", err)
	}
	defer func() { _ = unix.Close(s) }()
	for _, set := range []struct {
		request uint
		address netip.Addr
	}{{unix.SIOCSIFADDR, tunnelAddress}, {unix.SIOCSIFNETMASK, netip.MustParseAddr("255.255.255.255")}} {
		if err := r.SetInet4Addr(set.address.AsSlice()); err != nil {
			return err
		}
		if err := unix.IoctlIfreq(s, set.request, r); err != nil {
			return os.NewSyscallError("the address of "+linkName, err)
		}
	}
	if err := unix.IoctlIfreq(s, unix.SIOCGIFFLAGS, r); err != nil {
		return os.NewSyscallError("SIOCGIFFLAGS", err)
	}
	r.SetUint16(r.Uint16() | unix.IFF_UP)
	if err := unix.IoctlIfreq(s, unix.SIOCSIFFLAGS, r); err != nil {
		return os.NewSyscallError("SIOCSIFFLAGS", err)
	}
	return nil
}

// works reports whether the link is still as it was made. links are those of now.
func (t *tunnel) works(links []kernelLink) bool {
	if t.lasting {
		return slices.ContainsFunc(links, func(l kernelLink) bool {
			return l.index == t.index && l.name == linkName && l.flags&flagUp != 0
		})
	}
	select {
	case <-t.gone:
		return false
	default:
		return true
	}
}

// close ends the TUN link. A lasting link stays until dropLink.
func (t *tunnel) close() {
	if t.end != nil {
		t.end()
	}
}
