package oslinux

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
)

// OS implements platform.OS.
type OS struct {
	opts  platform.Options
	log   *slog.Logger
	paths paths

	// The system, or what a test puts in its place.
	bus      *bus
	resolved resolver
	managed  func(ctx context.Context) (byLink map[string]linkDNS, vpn map[string]bool, ok bool)
	filter   filter
	kernel   func() (kernelState, error)
	openLink func(lasting bool) (*tunnel, error)
	dropLink func() error
	meet     func(ctx context.Context, link string, addr netip.Addr)

	mu       sync.Mutex // Steer, Release and the repairs in between
	steering steering
	target   atomic.Pointer[platform.Target] // the last one that was tried
	own      atomic.Int64                    // the index of the agent's link
	// unfiltered is set when a table of the packet filter was deleted.
	unfiltered atomic.Bool

	macLock sync.Mutex
	macs    map[gateway]string
	met     map[gateway]bool

	lastLock sync.Mutex
	last     *platform.Network // what the engine knows

	watching sync.Once
	closing  sync.Once
	events   *desktop.Events
	ctx      context.Context //nolint:containedctx // the time of the watchers, which Close ends
	stop     context.CancelFunc
	work     sync.WaitGroup
}

// New returns the adapter for this machine. It changes nothing on the system.
func New(opts platform.Options) (platform.OS, error) { return newOS(opts), nil }

func newOS(opts platform.Options) *OS {
	opts.StateDir = cmp.Or(opts.StateDir, store.DefaultDir)
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	b := new(bus)
	o := &OS{
		opts: opts, log: opts.Logger, paths: systemPaths(opts.StateDir),
		bus: b, resolved: b, managed: b.managed, filter: nft{}, kernel: kernel, openLink: openLink, dropLink: dropLink, meet: meet,
		macs: map[gateway]string{}, met: map[gateway]bool{},
	}
	o.ctx, o.stop = context.WithCancel(context.Background())
	return o
}

// Close implements platform.OS. The link of an open group goes with the process, so it goes
// here, too; that of a closed one stays.
func (o *OS) Close() error {
	o.closing.Do(func() {
		o.stop()
		o.watching.Do(func() {}) // no watcher starts any more
		o.work.Wait()
		if o.events != nil {
			o.events.Close()
		}
		o.bus.close()
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.steering.tunnel != nil {
			o.steering.tunnel.close()
			o.steering.tunnel = nil
		}
	})
	return nil
}

// Listen implements platform.OS.
func (o *OS) Listen(ctx context.Context, at netip.AddrPort) (net.PacketConn, net.Listener, error) {
	return platform.ListenLoopback(ctx, new(net.ListenConfig), at)
}

// Dial implements platform.OS. The mark lets the socket through strict mode. A socket for
// one link is bound to it, so that neither a VPN nor another network gets what is meant
// for its resolvers.
func (o *OS) Dial(ctx context.Context, link int, network string, to netip.AddrPort) (net.Conn, error) {
	bound := ""
	if link != 0 && !to.Addr().IsLoopback() { // a resolver on this machine answers on no link
		i, err := net.InterfaceByIndex(link)
		if err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Addr: net.TCPAddrFromAddrPort(to), Err: err}
		}
		bound = i.Name
	}
	d := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
		return control(raw, func(fd int) error {
			if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK, mark); err != nil && !errors.Is(err, unix.EPERM) {
				return os.NewSyscallError("SO_MARK", err)
			}
			if bound == "" {
				return nil
			}
			// Kernels before 5.7 want a right that the service does not have (CAP_NET_RAW).
			// The route to the resolver then decides, as it does for every program.
			if err := unix.BindToDevice(fd, bound); !errors.Is(err, unix.EPERM) {
				return os.NewSyscallError("SO_BINDTODEVICE", err)
			}
			return nil
		})
	}}
	return d.DialContext(ctx, network, to.String())
}

// Seal implements platform.OS: the rights of the file are the protection.
func (o *OS) Seal(plain []byte) ([]byte, error) { return plain, nil }

// Open implements platform.OS.
func (o *OS) Open(sealed []byte) ([]byte, error) { return sealed, nil }

// MachineID implements platform.OS.
func (o *OS) MachineID() (string, error) {
	b, err := readFile("/etc/machine-id")
	if err != nil {
		return "", err
	}
	return machineID(string(b))
}

// Facts implements platform.OS.
func (o *OS) Facts() platform.Facts {
	host, err := os.Hostname()
	if err != nil {
		o.log.Warn("the computer has no name", "error", err)
	}
	release, err := readFile("/etc/os-release")
	if err != nil {
		release, _ = readFile("/usr/lib/os-release")
	}
	// A file of /proc says that it is empty, and is not.
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return platform.Facts{Hostname: host, OSVersion: osVersion(string(release)), BootID: strings.TrimSpace(string(boot))}
}

// Events implements platform.OS.
func (o *OS) Events() <-chan platform.Event {
	o.watching.Do(func() {
		o.events = desktop.NewEvents()
		o.work.Go(o.watch)
	})
	if o.events == nil { // after Close
		c := make(chan platform.Event)
		close(c)
		return c
	}
	return o.events.C()
}
