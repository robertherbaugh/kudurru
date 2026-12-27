package oswin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/windows"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
)

// system is Windows.
type system struct {
	dir    string
	log    *slog.Logger
	table  *table
	wall   firewall
	events *desktop.Events

	watch   sync.Once
	stop    context.CancelFunc
	ctx     context.Context
	working sync.WaitGroup

	mu    sync.Mutex
	taken map[netip.Addr]bool // where Listen failed
	stub  netip.AddrPort      // where it did not
}

// New returns the adapter for this machine. It changes nothing on the system.
func New(o platform.Options) (platform.OS, error) {
	if n := build(); n < oldest {
		return nil, fmt.Errorf("this version of Windows (build %d) is too old; the agent needs Windows 11 or Windows 10 22H2: %w", n, platform.ErrNotSupported)
	}
	if o.StateDir == "" {
		base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
		if err != nil {
			return nil, err
		}
		o.StateDir = filepath.Join(base, folderName)
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Journal == nil {
		o.Journal = noJournal{}
	}
	s := &system{dir: o.StateDir, log: o.Logger, table: &table{reg: machineHive(), journal: o.Journal}, events: desktop.NewEvents(), taken: map[netip.Addr]bool{}}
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

// Events implements platform.OS. Watching begins with the first call, because a command
// has no use for it.
func (s *system) Events() <-chan platform.Event {
	s.watch.Do(func() {
		if stop, err := watchSystem(s.events); err != nil {
			s.log.Error("changes of the network are noticed late", "error", err)
		} else {
			s.working.Go(func() {
				<-s.ctx.Done()
				stop()
			})
		}
		// The rules: one that somebody took away, and one of a VPN that came or went.
		others := func() string { return fmt.Sprint(s.table.others()) }
		known, managed := others(), values(keyManaged)
		var mu sync.Mutex
		rules := func() {
			mu.Lock()
			defer mu.Unlock()
			if s.table.disturbed() {
				s.events.Emit(platform.EventSteering)
			}
			if now := others(); now != known {
				known = now
				s.events.Emit(platform.EventNetwork)
			}
		}
		s.working.Go(func() { watchKey(s.ctx, keyDNSClient, rules) })
		s.working.Go(func() {
			watchKey(s.ctx, keyPolicies, func() {
				rules()
				if now := values(keyManaged); now != managed {
					managed = now
					s.events.Emit(platform.EventPolicy)
				}
			})
		})
		// Windows has no message for a DNS server that changed; it writes it here.
		for _, key := range []string{`SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces`, `SYSTEM\CurrentControlSet\Services\Tcpip6\Parameters\Interfaces`} {
			first := true
			s.working.Go(func() {
				watchKey(s.ctx, key, func() {
					if !first {
						s.events.Emit(platform.EventNetwork)
					}
					first = false
				})
			})
		}
	})
	return s.events.C()
}

const keyManaged = keyPolicies + `\Kudurru\Agent`

// Steer implements platform.OS. Target.KeepSuffix has no part here: the rules of a VPN for
// its own domains are more specific than the agent's, so Windows prefers them by itself.
func (s *system) Steer(_ context.Context, t platform.Target) error {
	if t.Stub.Port() != 53 {
		return errors.New("a rule of Windows cannot name a port, so the stub has to have port 53")
	}
	if err := s.table.steer(t.Stub.Addr(), t.Sticky); err != nil {
		s.wall.close() // names go elsewhere, and nothing may be in their way
		return err
	}
	stub, strict := s.wall.set(t.Strict)
	if stub != nil {
		s.log.Warn("a VPN that blocks DNS could also cut off the agent", "error", stub)
	}
	if t.Strict && strict != nil {
		return fmt.Errorf("%w: %w", platform.ErrStrict, strict)
	}
	return nil
}

// Release implements platform.OS.
func (s *system) Release(context.Context) error {
	s.wall.close()
	return s.table.release()
}

// Close implements platform.OS.
func (s *system) Close() error {
	s.stop()
	s.working.Wait()
	s.events.Close()
	s.wall.close()
	return nil
}

// Findings implements platform.OS.
func (s *system) Findings(ctx context.Context) []platform.Finding {
	var out []platform.Finding
	s.mu.Lock()
	taken, stub := slices.Collect(maps.Keys(s.taken)), s.stub
	s.mu.Unlock()
	if len(taken) > 0 {
		var names []string
		for _, pid := range holders(sockets(), taken, uint32(os.Getpid())) { //nolint:gosec // G115: an identifier of Windows
			if name := ipc.PlainText(nameOf(pid), 60, false); name != "" && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		out = append(out, portBusy(names, stub.IsValid()))
	}
	if f := s.table.owner(); f != nil {
		out = append(out, foreignOwner(ipc.PlainText(f.Title, 60, false)))
	}
	if s.wall.broken() {
		out = append(out, strictUnavailable())
	}
	if stub.IsValid() && !answers(ctx, stub) {
		out = append(out, stubCutOff())
	}
	return out
}

// answers asks the stub for a name that it answers itself (11.7 of
// dev-docs/device-agent.md).
func answers(ctx context.Context, stub netip.AddrPort) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	q := new(dns.Msg)
	q.SetQuestion("reach.probe.kudurru-agent.internal.", dns.TypeA)
	for range 2 {
		c := dns.Client{Net: "udp", Timeout: time.Second, Dialer: &net.Dialer{Timeout: time.Second}}
		if r, _, err := c.ExchangeContext(ctx, q, stub.String()); err == nil && r != nil {
			return true
		}
	}
	return false
}
