package osdarwin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
)

const (
	stateFolder = "/Library/Application Support/Kudurru Agent"
	policyFile  = "/Library/Managed Preferences/io.kudurru.agent.plist"

	// oldest is the first version that the agent runs on.
	oldest = 15

	// lookEvery is how often the settings are compared: macOS tells nobody about them
	// without its frameworks.
	lookEvery = 20 * time.Second
	clockTick = 5 * time.Second
)

// system is a Mac.
type system struct {
	dir     string
	log     *slog.Logger
	table   *table
	version string
	events  *desktop.Events

	watch   sync.Once
	ctx     context.Context
	stop    context.CancelFunc
	working sync.WaitGroup

	mu     sync.Mutex
	taken  bool // Listen failed
	strict bool // wanted, and not available
}

// New returns the adapter for this machine. It changes nothing on the system.
func New(o platform.Options) (platform.OS, error) {
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return nil, fmt.Errorf("the version of macOS cannot be read: %w", err)
	}
	first, _, _ := strings.Cut(version, ".")
	if n, err := strconv.Atoi(first); err != nil || n < oldest {
		return nil, fmt.Errorf("macOS %s is too old; the agent needs macOS %d: %w", version, oldest, platform.ErrNotSupported)
	}
	if o.StateDir == "" {
		o.StateDir = stateFolder
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Journal == nil {
		o.Journal = noJournal{}
	}
	s := &system{dir: o.StateDir, log: o.Logger, table: &table{run: run, journal: o.Journal}, version: version, events: desktop.NewEvents()}
	s.ctx, s.stop = context.WithCancel(context.Background())
	return s, nil
}

// noJournal is for a command that changes nothing.
type noJournal struct{}

func (noJournal) Entries() []platform.JournalEntry { return nil }
func (noJournal) Add(platform.JournalEntry) error {
	return errors.New("there is no journal, so nothing is changed")
}
func (noJournal) Remove() error { return nil }

// Network implements platform.OS.
func (s *system) Network(ctx context.Context) (platform.Network, error) {
	all, err := net.Interfaces()
	if err != nil {
		return platform.Network{}, err
	}
	var cards []card
	for _, i := range all {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagRunning == 0 {
			continue
		}
		if a, err := i.Addrs(); err == nil && len(a) > 0 {
			cards = append(cards, card{Index: i.Index, Name: i.Name})
		}
	}
	return look(ctx, run, s.table, cards)
}

// Events implements platform.OS. Watching begins with the first call, because a command
// has no use for it.
func (s *system) Events() <-chan platform.Event {
	s.watch.Do(func() {
		s.working.Go(func() {
			if err := s.watchRoutes(); err != nil {
				s.log.Error("changes of the network are noticed late", "error", err)
			}
		})
		s.working.Go(s.watchSettings)
		s.working.Go(s.watchClock)
	})
	return s.events.C()
}

// watchRoutes reads the messages of the kernel about interfaces, addresses and routes. The
// content does not matter: the core then asks Network.
func (s *system) watchRoutes() error {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err != nil {
		return err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		return errors.Join(err, unix.Close(fd))
	}
	f := os.NewFile(uintptr(fd), "route") //nolint:gosec // G115: a descriptor
	stop := context.AfterFunc(s.ctx, func() { _ = f.SetReadDeadline(time.Now()) })
	defer func() {
		stop()
		_ = f.Close()
	}()
	b := make([]byte, 4<<10)
	for {
		n, err := f.Read(b)
		switch {
		case s.ctx.Err() != nil:
			return nil
		case errors.Is(err, unix.ENOBUFS): // some were lost, which is as good as one
		case err != nil:
			return err
		case n < 4 || !tells(b[3]):
			continue
		}
		s.events.Emit(platform.EventNetwork)
	}
}

// tells reports whether a message of the kernel is about something that Network shows. The
// others are answers to programs that ask for a route, such as this one.
func tells(kind byte) bool {
	switch kind {
	case unix.RTM_ADD, unix.RTM_DELETE, unix.RTM_CHANGE, unix.RTM_NEWADDR, unix.RTM_DELADDR, unix.RTM_IFINFO:
		return true
	default:
		return false
	}
}

func (s *system) watchSettings() {
	policy := func() string {
		if i, err := os.Lstat(policyFile); err == nil {
			return fmt.Sprint(i.ModTime(), i.Size())
		}
		return ""
	}
	known := policy()
	servers := ""
	for pause(s.ctx, lookEvery) == nil {
		if s.table.disturbed(s.ctx) {
			s.events.Emit(platform.EventSteering)
		}
		if now := policy(); now != known {
			known = now
			s.events.Emit(platform.EventPolicy)
		}
		// A DHCP server can name other DNS servers without a change of the address.
		if n, err := s.Network(s.ctx); err == nil {
			if now := fmt.Sprint(n); now != servers {
				if servers != "" {
					s.events.Emit(platform.EventNetwork)
				}
				servers = now
			}
		}
	}
}

func (s *system) watchClock() {
	last := time.Now()
	for pause(s.ctx, clockTick) == nil {
		now := time.Now()
		if slept(now.Round(0).Sub(last.Round(0)), now.Sub(last)) {
			s.events.Emit(platform.EventWake)
		}
		last = now
	}
}

// Steer implements platform.OS. Target.Sticky has no part here: the setting outlives a
// restart in every group, which is a known gap of the preview. Neither has
// Target.KeepSuffix: macOS asks the servers of a VPN for its domains by itself.
func (s *system) Steer(ctx context.Context, t platform.Target) error {
	if t.Stub.Port() != 53 || t.Stub.Addr() != netip.MustParseAddr(stubAddr) {
		return errors.New("on macOS the stub has to have the address 127.0.0.1:53")
	}
	if err := s.table.steer(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	s.strict = t.Strict
	s.mu.Unlock()
	if err := s.Flush(ctx); err != nil {
		s.log.Warn("the DNS cache of macOS was not emptied", "error", err)
	}
	if t.Strict {
		return fmt.Errorf("the preview for macOS has none: %w", platform.ErrStrict)
	}
	return nil
}

// Release implements platform.OS.
func (s *system) Release(ctx context.Context) error {
	s.mu.Lock()
	s.strict = false
	s.mu.Unlock()
	if len(s.table.journal.Entries()) == 0 {
		return nil
	}
	if err := s.table.release(ctx); err != nil {
		return err
	}
	if err := s.Flush(ctx); err != nil {
		s.log.Warn("the DNS cache of macOS was not emptied", "error", err)
	}
	return nil
}

// Flush implements platform.OS.
func (s *system) Flush(ctx context.Context) error {
	_, err := run(ctx, dscacheutil, "-flushcache")
	_, hup := run(ctx, killall, "-HUP", "mDNSResponder")
	return errors.Join(err, hup)
}

// Listen implements platform.OS.
func (s *system) Listen(ctx context.Context, at netip.AddrPort) (net.PacketConn, net.Listener, error) {
	pc, l, err := platform.ListenLoopback(ctx, new(net.ListenConfig), at)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken = err != nil
	return pc, l, err
}

// Dial sends through one interface, whatever the routes say. Loopback is on none of them.
func (s *system) Dial(ctx context.Context, link int, network string, to netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{}
	if a := to.Addr(); link != 0 && a.Is6() && a.IsLinkLocalUnicast() && a.Zone() == "" {
		// A link-local server, such as the one of a phone's hotspot, needs its link as the
		// zone; the bound interface alone does not give the address a scope.
		to = netip.AddrPortFrom(a.WithZone(strconv.Itoa(link)), to.Port())
	}
	if link != 0 && !to.Addr().IsLoopback() {
		d.Control = func(network, _ string, c syscall.RawConn) error {
			var inner error
			err := c.Control(func(fd uintptr) {
				if strings.HasSuffix(network, "6") { // Go says which one it uses
					inner = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, link) //nolint:gosec // G115: a descriptor
				} else {
					inner = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, link) //nolint:gosec // G115: a descriptor
				}
			})
			return errors.Join(err, inner)
		}
	}
	return d.DialContext(ctx, network, to.String())
}

// Seal and Open leave a secret as it is: the mode of its file protects it (11.8).
func (s *system) Seal(plain []byte) ([]byte, error)  { return plain, nil }
func (s *system) Open(sealed []byte) ([]byte, error) { return sealed, nil }

// MachineID implements platform.OS.
func (s *system) MachineID() (string, error) {
	text, err := run(s.ctx, ioreg, "-rd1", "-c", "IOPlatformExpertDevice")
	if err != nil {
		return "", fmt.Errorf("the identity of this Mac cannot be read: %w", err)
	}
	if id := parseMachineID(text); id != "" {
		return id, nil
	}
	return "", errors.New("this Mac does not tell its identity")
}

// Facts implements platform.OS.
func (s *system) Facts() platform.Facts {
	f := platform.Facts{OSVersion: s.version}
	if name, err := run(s.ctx, scutil, "--get", "ComputerName"); err == nil {
		f.Hostname = strings.TrimSpace(name)
	}
	if f.Hostname == "" {
		f.Hostname, _ = os.Hostname()
	}
	f.BootID, _ = unix.Sysctl("kern.bootsessionuuid")
	return f
}

// InstallProgram implements platform.OS.
func (s *system) InstallProgram(src string) (string, error) {
	return install(src, programFolder, "/", 0)
}

// PrepareState implements platform.OS.
func (s *system) PrepareState() error { return prepareState(s.dir, 0) }

// Findings implements platform.OS.
func (s *system) Findings(ctx context.Context) []platform.Finding {
	s.mu.Lock()
	taken, strict := s.taken, s.strict
	s.mu.Unlock()
	var out []platform.Finding
	if taken {
		var names []string
		// It ends with an error when there is nobody.
		if text, err := run(ctx, lsof, "-nP", "-iUDP:53", "-iTCP:53", "-F", "pcn"); err == nil {
			for _, n := range parseHolders(text, strconv.Itoa(os.Getpid())) {
				names = append(names, ipc.PlainText(n, 60, false))
			}
		}
		out = append(out, portBusy(names))
	}
	if strict {
		out = append(out, strictUnavailable())
	}
	return out
}

// Close implements platform.OS.
func (s *system) Close() error {
	s.stop()
	s.working.Wait()
	s.events.Close()
	return nil
}
