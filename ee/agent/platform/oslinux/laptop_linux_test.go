package oslinux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
)

var (
	stubAt  = netip.MustParseAddrPort("127.0.0.55:53")
	routerA = netip.MustParseAddr("192.168.1.1")
	macA    = "\x02\x00\x00\x00\x00\x01"
)

const (
	wifi = 2 // the index of the link that the network is on
	vpn  = 7
)

// laptop is a computer: its kernel, systemd-resolved and packet filter are in memory, its
// files in a folder of the test. It goes on when the process of the agent ends.
type laptop struct {
	t   *testing.T
	dir string

	mu       sync.Mutex
	kernel   kernelState
	nextLink int
	dns      map[int]linkDNS // systemd-resolved; nil when it does not run
	networkd map[int]bool    // links that refuse other settings
	nm       map[string]linkDNS
	noTun    bool
	noDummy  bool
	noNft    bool
	table    bool
	flushes  int

	// The process that dies: dieAt counts its changes of the system, from 1.
	steps, dieAt int
	log          []string
}

var errDead = errors.New("the process is dead")

func newLaptop(t *testing.T) *laptop {
	t.Helper()
	l := &laptop{t: t, dir: t.TempDir(), nextLink: 100, networkd: map[int]bool{}}
	for _, d := range []string{"etc", "run", "state"} {
		if err := os.Mkdir(filepath.Join(l.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	l.kernel = kernelState{
		links: []kernelLink{
			{index: 1, name: "lo", hardware: arpLoopback, flags: flagUp | flagLoopback},
			{index: wifi, name: "wlan0", hardware: 1, flags: flagUp},
		},
		addressed: map[int]bool{wifi: true},
		routes:    []route{{dst: netip.MustParsePrefix("0.0.0.0/0"), gateway: routerA, oif: wifi, metric: 600, table: tableMain}},
		neighbors: []neighbor{{oif: wifi, addr: routerA, mac: macA}},
	}
	return l
}

// withResolved makes it a computer with systemd-resolved and its stub file.
func (l *laptop) withResolved() *laptop {
	l.dns = map[int]linkDNS{wifi: {
		servers: []netip.AddrPort{netip.MustParseAddrPort("192.168.1.1:53")},
		domains: []domain{{Name: "home.example"}, {Name: "org", Route: true}},
	}}
	l.write("run/stub-resolv.conf", "nameserver 127.0.0.53\noptions edns0 trust-ad\nsearch home.example\n")
	l.link("etc/resolv.conf", "../run/stub-resolv.conf")
	return l
}

func (l *laptop) path(name string) string { return filepath.Join(l.dir, name) }

func (l *laptop) write(name, content string) {
	l.t.Helper()
	if err := errors.Join(put(l.path(name), original{Content: []byte(content), Mode: 0o644})); err != nil {
		l.t.Fatal(err)
	}
}

func (l *laptop) link(name, to string) {
	l.t.Helper()
	if err := put(l.path(name), original{Link: to}); err != nil {
		l.t.Fatal(err)
	}
}

func (l *laptop) read(name string) string {
	l.t.Helper()
	b, err := os.ReadFile(l.path(name))
	if err != nil {
		l.t.Fatal(err)
	}
	return string(b)
}

// change is one change of the system by the agent.
func (l *laptop) change(what string, f func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dieAt > 0 && l.steps+1 >= l.dieAt {
		return errDead
	}
	l.steps++
	l.log = append(l.log, what)
	return f()
}

func (l *laptop) dead() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dieAt > 0 && l.steps+1 >= l.dieAt
}

// boot starts a process of the agent on this computer.
func (l *laptop) boot() *OS {
	l.t.Helper()
	l.mu.Lock()
	l.steps, l.dieAt, l.log = 0, 0, nil
	l.mu.Unlock()
	state := l.path("state")
	o := newOS(platform.Options{StateDir: state, Journal: counted{l, store.New(state).Journal()}, Logger: slog.New(slog.DiscardHandler)})
	o.paths = paths{
		resolv: l.path("etc/resolv.conf"), stub: l.path("run/stub-resolv.conf"), managed: l.path("etc/managed.json"), state: state,
		watched: []string{l.path("run/resolv.conf")}, links: []string{l.path("run/netif")},
		put: func(path string, f original) error {
			err := l.change("write "+filepath.Base(path), func() error { return put(path, f) })
			if errors.Is(err, errDead) { // a kill in the middle of writing leaves this
				return errors.Join(err, os.WriteFile(path+".kudurru-1234", []byte(marker[:20]), 0o600))
			}
			return err
		},
	}
	o.resolved, o.filter = fakeResolved{l}, fakeFilter{l}
	o.managed = func(context.Context) (map[string]linkDNS, map[string]bool, bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		return maps.Clone(l.nm), nil, l.nm != nil
	}
	o.kernel = func() (kernelState, error) {
		if l.dead() {
			return kernelState{}, errDead
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		k := l.kernel
		k.links = slices.Clone(k.links)
		return k, nil
	}
	o.openLink, o.dropLink = l.openLink, l.dropLink
	o.meet = func(context.Context, string, netip.Addr) {}
	return o
}

// exit is the end of a process, however it came: the kernel takes its TUN link away.
func (l *laptop) exit(o *OS) {
	l.mu.Lock()
	l.steps, l.dieAt = 0, 0
	l.mu.Unlock()
	if t := o.steering.tunnel; t != nil {
		t.close()
		o.steering.tunnel = nil
	}
	if err := o.Close(); err != nil {
		l.t.Fatal(err)
	}
}

func (l *laptop) own() (kernelLink, bool) {
	for _, k := range l.kernel.links {
		if k.name == linkName {
			return k, true
		}
	}
	return kernelLink{}, false
}

func (l *laptop) removeLink(index int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.kernel.links = slices.DeleteFunc(slices.Clone(l.kernel.links), func(k kernelLink) bool { return k.index == index })
	delete(l.dns, index)
}

func (l *laptop) openLink(lasting bool) (*tunnel, error) {
	t := &tunnel{lasting: lasting}
	err := l.change(fmt.Sprintf("open link, lasting %v", lasting), func() error {
		switch {
		case lasting && l.noDummy:
			return errNoLasting
		case !lasting && l.noTun:
			return errNoTunnel
		}
		old, there := l.own()
		if there && lasting {
			t.index = old.index
			return nil
		}
		if there {
			l.kernel.links = slices.DeleteFunc(slices.Clone(l.kernel.links), func(k kernelLink) bool { return k.index == old.index })
			delete(l.dns, old.index)
		}
		l.nextLink++
		t.index = l.nextLink
		kind := "tun"
		if lasting {
			kind = lastingKind
		}
		l.kernel.links = append(slices.Clone(l.kernel.links), kernelLink{index: t.index, name: linkName, kind: kind, hardware: 0xfffe, flags: flagUp})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !lasting {
		gone := make(chan struct{})
		t.gone = gone
		t.end = func() { close(gone); l.removeLink(t.index) }
	}
	return t, nil
}

func (l *laptop) dropLink() error {
	l.mu.Lock()
	k, there := l.own()
	l.mu.Unlock()
	if !there || k.kind != lastingKind {
		if l.dead() {
			return errDead
		}
		return nil
	}
	return l.change("drop link", func() error {
		l.kernel.links = slices.DeleteFunc(slices.Clone(l.kernel.links), func(x kernelLink) bool { return x.index == k.index })
		delete(l.dns, k.index)
		return nil
	})
}

// picture is everything that the agent may change, as text.
func (l *laptop) picture() string {
	l.t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var b strings.Builder
	for _, k := range l.kernel.links {
		d := l.dns[k.index]
		fmt.Fprintf(&b, "%s %v %v\n", k.name, d.servers, d.domains)
	}
	info, err := os.Lstat(l.path("etc/resolv.conf"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		b.WriteString("no resolv.conf\n")
	case err != nil:
		l.t.Fatal(err)
	case info.Mode()&fs.ModeSymlink != 0:
		to, _ := os.Readlink(l.path("etc/resolv.conf"))
		fmt.Fprintf(&b, "resolv.conf -> %s\n", to)
	default:
		c, err := os.ReadFile(l.path("etc/resolv.conf"))
		fmt.Fprintf(&b, "resolv.conf %v %q %v\n", info.Mode(), c, err)
	}
	fmt.Fprintf(&b, "filter %v\n", l.table)
	left, _ := filepath.Glob(l.path("etc/*kudurru*"))
	fmt.Fprintf(&b, "left %v\n", left)
	return b.String()
}

// clean fails unless the state folder says that nothing is steered.
func (l *laptop) clean() {
	l.t.Helper()
	for _, name := range []string{savedFile, absentFile, stickyFile} {
		if _, err := os.Lstat(filepath.Join(l.path("state"), name)); !errors.Is(err, fs.ErrNotExist) {
			l.t.Errorf("%s is still there: %v", name, err)
		}
	}
	if left, _ := filepath.Glob(l.path("state/*.kudurru-*")); len(left) > 0 {
		l.t.Errorf("left %v", left)
	}
	if e := store.New(l.path("state")).Journal().Entries(); len(e) > 0 {
		l.t.Errorf("the journal still has %d entries", len(e))
	}
}

// asks is where the programs of this computer send a name: to the stub, or else to the
// network.
func (l *laptop) asks(name string) (stub bool) {
	content, _ := os.ReadFile(l.path("etc/resolv.conf"))
	servers := parseResolv(content, netip.AddrPort{}).servers
	if len(servers) > 0 && servers[0] == stubAt {
		return true
	}
	if len(servers) == 0 || servers[0].Addr() != resolvedStub {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	best, to := -1, 0
	for _, index := range slices.Sorted(maps.Keys(l.dns)) {
		for _, d := range l.dns[index].domains {
			if (d.Name == "" || name == d.Name || strings.HasSuffix(name, "."+d.Name)) && len(d.Name) > best {
				best, to = len(d.Name), index
			}
		}
	}
	return best >= 0 && slices.Equal(l.dns[to].servers, []netip.AddrPort{stubAt})
}

// counted counts the changes of the journal with those of the system.
type counted struct {
	l *laptop
	*store.Journal
}

func (c counted) Add(e platform.JournalEntry) error {
	return c.l.change("journal + "+e.Kind, func() error { return c.Journal.Add(e) })
}

func (c counted) Remove() error { return c.l.change("journal -", c.Journal.Remove) }

type fakeResolved struct{ l *laptop }

func (f fakeResolved) state(context.Context) (map[int]linkDNS, error) {
	if f.l.dead() {
		return nil, errDead
	}
	f.l.mu.Lock()
	defer f.l.mu.Unlock()
	if f.l.dns == nil {
		return nil, errNoResolved
	}
	out := map[int]linkDNS{}
	for index, d := range f.l.dns { // systemd-resolved does not name empty ones
		if len(d.servers)+len(d.domains) > 0 {
			out[index] = linkDNS{slices.Clone(d.servers), slices.Clone(d.domains)}
		}
	}
	return out, nil
}

func (f fakeResolved) steer(_ context.Context, index int, stub netip.AddrPort, domains []domain) error {
	return f.l.change("steer own link", func() error {
		if k, there := f.l.own(); !there || k.index != index {
			return errors.New("no such link")
		}
		if f.l.networkd[0] {
			return errManaged
		}
		f.l.dns[index] = linkDNS{[]netip.AddrPort{stub}, slices.Clone(domains)}
		return nil
	})
}

func (f fakeResolved) setDomains(_ context.Context, index int, domains []domain) error {
	return f.l.change(fmt.Sprintf("domains of link %d", index), func() error {
		if f.l.networkd[index] {
			return errManaged
		}
		d := f.l.dns[index]
		d.domains = slices.Clone(domains)
		f.l.dns[index] = d
		return nil
	})
}

func (f fakeResolved) flush(context.Context) error { f.l.flushes++; return nil }

type fakeFilter struct{ l *laptop }

func (f fakeFilter) has(context.Context) (bool, error) {
	if f.l.dead() {
		return false, errDead
	}
	f.l.mu.Lock()
	defer f.l.mu.Unlock()
	if f.l.noNft {
		return false, errNoFilter
	}
	return f.l.table, nil
}

func (f fakeFilter) run(_ context.Context, rules string) error {
	return f.l.change("nft", func() error {
		if f.l.noNft {
			return errNoFilter
		}
		f.l.table = rules == nftRules
		return nil
	})
}
