package fake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// Machine is a computer. Its settings are what the agent must bring back when it goes.
type Machine struct {
	Net *Net
	// Addr is the address that the machine dials from.
	Addr netip.Addr

	mu       sync.Mutex
	network  platform.Network
	settings map[string]string
	facts    platform.Facts
	id       string
	hijack   string
	findings []platform.Finding
	open     map[*OS]struct{}
	steps    int
	killAt   int
	flushes  int
	noIPv4   bool
	noStrict bool
	taken    map[netip.AddrPort]bool
	traces   bool
}

// The settings of a Machine. A value "network" is what an untouched machine has.
const (
	SettingDNS     = "dns"     // who answers: "network" or the address of a stub
	SettingDomains = "domains" // the domains of the links, separated by spaces
	SettingStrict  = "strict"  // "off" or "on"
	SettingSticky  = "sticky"  // whether SettingDNS survives a reboot
)

// NewMachine returns a computer without a network.
func NewMachine(n *Net) *Machine {
	return &Machine{
		Net: n, Addr: netip.MustParseAddr("192.0.2.200"), id: "4c4c4544-0042-3510-8052-b4c04f564433",
		settings: map[string]string{SettingDNS: "network", SettingDomains: "", SettingStrict: "off", SettingSticky: "no"},
		facts:    platform.Facts{Hostname: "Danas Laptop", OSVersion: "10.0.26200", BootID: "boot-1"},
		open:     map[*OS]struct{}{}, taken: map[netip.AddrPort]bool{},
	}
}

// Killed is the panic of a step chosen with KillAt.
type Killed struct{ Step int }

func (k Killed) String() string { return fmt.Sprintf("killed at step %d", k.Step) }

// KillAt makes the n-th step of the next Steer or Release calls panic with Killed; each
// change of a setting and each change of the journal is one step. 0 turns it off. It
// returns the number of steps since the last call.
func (m *Machine) KillAt(n int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	steps := m.steps
	m.steps, m.killAt = 0, n
	return steps
}

func (m *Machine) step() {
	m.mu.Lock()
	m.steps++
	n, kill := m.steps, m.steps == m.killAt
	m.mu.Unlock()
	if kill {
		panic(Killed{n})
	}
}

// Settings returns a copy of all settings.
func (m *Machine) Settings() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.settings)
}

// Change is somebody else who changes a setting.
func (m *Machine) Change(key, value string) {
	m.mu.Lock()
	m.settings[key] = value
	m.mu.Unlock()
	m.emit(platform.EventSteering)
}

// Hijack makes another program answer the queries of the system, whatever the settings
// say. An empty name ends that.
func (m *Machine) Hijack(program string) {
	m.mu.Lock()
	m.hijack = program
	m.mu.Unlock()
}

// Take makes another program listen on an address.
func (m *Machine) Take(at netip.AddrPort) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.taken[at] = true
}

// SetFindings adds results of the diagnosis.
func (m *Machine) SetFindings(f ...platform.Finding) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.findings = f
}

// SetIPv4 removes or adds the IPv4 route.
func (m *Machine) SetIPv4(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.noIPv4 = !on
}

// SetStrictAvailable says whether Target.Strict works here.
func (m *Machine) SetStrictAvailable(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.noStrict = !on
}

// SetNetwork moves the machine to another network, or changes the present one when the ID
// is the same. Connections do not survive a move.
func (m *Machine) SetNetwork(n platform.Network) {
	m.mu.Lock()
	moved := m.network.ID != "" && m.network.ID != n.ID
	m.network = n
	m.mu.Unlock()
	if moved {
		m.Net.Sever(m.Addr)
	}
	m.emit(platform.EventNetwork)
}

// SetMachineID makes the machine a copy: the same disk in another computer. Without an
// ID it is a system that does not tell it.
func (m *Machine) SetMachineID(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.id = id
}

// SetFacts changes what the machine says about itself.
func (m *Machine) SetFacts(f platform.Facts) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.facts = f
}

// Reboot ends a volatile steering and gives the machine another boot ID.
func (m *Machine) Reboot() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.facts.BootID = fmt.Sprintf("boot-%d", rand.Uint64()) //nolint:gosec // G404: a name for a test
	if m.settings[SettingSticky] != "yes" {
		m.settings[SettingDNS] = "network"
	}
	m.settings[SettingStrict] = "off"
}

// Wake is what the system says after sleep.
func (m *Machine) Wake() { m.emit(platform.EventWake) }

// PolicyChanged says that the managed policy is another one.
func (m *Machine) PolicyChanged() { m.emit(platform.EventPolicy) }

// Flushes counts how often the DNS cache of the system was emptied.
func (m *Machine) Flushes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.flushes
}

func (m *Machine) emit(k platform.EventKind) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for o := range m.open {
		if !slices.Contains(o.pending, k) {
			o.pending = append(o.pending, k)
		}
		select {
		case o.wake <- struct{}{}:
		default:
		}
	}
}

// Query asks for a name as any program of the machine does, through whatever DNS server
// the settings name.
func (m *Machine) Query(ctx context.Context, name string, qtype uint16) (*dns.Msg, error) {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(name), qtype)
	q.SetEdns0(1232, false)
	return m.Ask(ctx, q)
}

// Ask is Query with a message of the caller's.
func (m *Machine) Ask(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	m.mu.Lock()
	server, hijack, network := m.settings[SettingDNS], m.hijack, m.network
	m.mu.Unlock()
	if hijack != "" {
		return nil, fmt.Errorf("fake: %s took the query", hijack)
	}
	var to netip.AddrPort
	if server != "network" {
		to = netip.MustParseAddrPort(server)
	} else {
		for _, l := range network.Links {
			if len(l.Resolvers) > 0 && (!to.IsValid() || l.Default) {
				to = l.Resolvers[0]
			}
		}
	}
	if !to.IsValid() {
		return nil, errors.New("fake: no DNS server")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exchange(ctx, func() (net.Conn, error) { return m.Net.Dial(ctx, "udp", netip.MustParseAddr("127.0.0.1"), to) }, q)
}

func exchange(ctx context.Context, dial func() (net.Conn, error), q *dns.Msg) (*dns.Msg, error) {
	c, err := dial()
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	if d, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(d)
	}
	wire, err := q.Pack()
	if err != nil {
		return nil, err
	}
	if _, err := c.Write(wire); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	n, err := c.Read(buf)
	if err != nil {
		return nil, err
	}
	r := new(dns.Msg)
	return r, r.Unpack(buf[:n])
}

// Lookup is the system's resolver for the steering probe (11.7): the answer does not
// matter, only where the query goes.
func (m *Machine) Lookup(ctx context.Context, name string) error {
	_, err := m.Query(ctx, name, dns.TypeA)
	return err
}

// OS is what one process sees of a Machine.
type OS struct {
	m       *Machine
	opts    platform.Options
	events  chan platform.Event
	wake    chan struct{}
	pending []platform.EventKind // under m.mu
	done    chan struct{}
	once    sync.Once
}

// New opens the machine for one process.
func (m *Machine) New(opts platform.Options) (*OS, error) {
	o := &OS{m: m, opts: opts, events: make(chan platform.Event), wake: make(chan struct{}, 1), done: make(chan struct{})}
	m.mu.Lock()
	m.open[o] = struct{}{}
	m.mu.Unlock()
	go o.deliver()
	return o, nil
}

func (o *OS) deliver() {
	defer close(o.events)
	for {
		select {
		case <-o.wake:
		case <-o.done:
			return
		}
		for {
			o.m.mu.Lock()
			if len(o.pending) == 0 {
				o.m.mu.Unlock()
				break
			}
			k := o.pending[0]
			o.pending = o.pending[1:]
			o.m.mu.Unlock()
			select {
			case o.events <- platform.Event{Kind: k}:
			case <-o.done:
				return
			}
		}
	}
}

// Network implements platform.OS.
func (o *OS) Network(context.Context) (platform.Network, error) {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	n := o.m.network
	n.Links = slices.Clone(n.Links)
	return n, nil
}

// Events implements platform.OS.
func (o *OS) Events() <-chan platform.Event { return o.events }

// undo is the content of a journal entry.
type undo struct {
	Key string `json:"key"`
	Old string `json:"old"`
	New string `json:"new"`
}

func (o *OS) set(key, value string) error {
	o.m.mu.Lock()
	old := o.m.settings[key]
	o.m.mu.Unlock()
	if old == value {
		return nil
	}
	// A repair of a setting that the agent already holds needs no second entry: the first
	// one has the original value.
	if !o.holds(key, value) {
		raw, err := json.Marshal(undo{key, old, value})
		if err != nil {
			return err
		}
		if err := o.opts.Journal.Add(platform.JournalEntry{Kind: "fake", Undo: raw}); err != nil {
			return err
		}
	}
	o.m.step()
	o.m.mu.Lock()
	o.m.settings[key] = value
	o.m.mu.Unlock()
	o.m.step()
	return nil
}

// holds reports whether the newest journal entry of a setting already has this value.
func (o *OS) holds(key, value string) bool {
	for _, e := range slices.Backward(o.opts.Journal.Entries()) {
		var u undo
		if json.Unmarshal(e.Undo, &u) == nil && u.Key == key {
			return u.New == value
		}
	}
	return false
}

// Steer implements platform.OS.
func (o *OS) Steer(_ context.Context, t platform.Target) error {
	sticky, strict := "no", "off"
	if t.Sticky {
		sticky = "yes"
	}
	o.m.mu.Lock()
	network, noStrict := o.m.network, o.m.noStrict
	o.m.mu.Unlock()
	if t.Strict && !noStrict {
		strict = "on"
	}
	var domains []string
	for _, l := range network.Links {
		for _, s := range l.Suffixes {
			if slices.Contains(t.KeepSuffix, s) {
				domains = append(domains, s)
			}
		}
	}
	for _, s := range [][2]string{
		{SettingDomains, strings.Join(domains, " ")}, {SettingSticky, sticky}, {SettingDNS, t.Stub.String()}, {SettingStrict, strict},
	} {
		if err := o.set(s[0], s[1]); err != nil {
			return err
		}
	}
	if t.Strict && noStrict {
		return fmt.Errorf("the packet filter is missing: %w", platform.ErrStrict)
	}
	return nil
}

// Release implements platform.OS.
func (o *OS) Release(context.Context) error {
	for {
		entries := o.opts.Journal.Entries()
		if len(entries) == 0 {
			o.m.mu.Lock()
			if o.m.traces {
				o.m.settings[SettingDNS], o.m.settings[SettingSticky], o.m.traces = "network", "no", false
			}
			o.m.mu.Unlock()
			return nil
		}
		e := entries[len(entries)-1]
		var u undo
		if err := json.Unmarshal(e.Undo, &u); e.Kind != "fake" || err != nil {
			return fmt.Errorf("fake: unknown journal entry %q", e.Kind)
		}
		o.m.mu.Lock()
		if o.m.settings[u.Key] == u.New {
			o.m.settings[u.Key] = u.Old
		}
		o.m.mu.Unlock()
		o.m.step()
		if err := o.opts.Journal.Remove(); err != nil {
			return err
		}
		o.m.step()
	}
}

// Traces says that the journal is lost, on purpose: from now on Release finds the settings
// of the agent by its name, as a real system lets it. Without this call a test would not
// notice an entry that is missing.
func (m *Machine) Traces() { m.mu.Lock(); m.traces = true; m.mu.Unlock() }

// Flush implements platform.OS.
func (o *OS) Flush(context.Context) error {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	o.m.flushes++
	return nil
}

// Listen implements platform.OS.
func (o *OS) Listen(_ context.Context, at netip.AddrPort) (net.PacketConn, net.Listener, error) {
	o.m.mu.Lock()
	taken := o.m.taken[at]
	o.m.mu.Unlock()
	if taken {
		return nil, nil, errors.New("fake: the address is in use")
	}
	pc, err := o.m.Net.ListenPacket(at)
	if err != nil {
		return nil, nil, err
	}
	l, err := o.m.Net.Listen(at)
	if err != nil {
		return nil, nil, errors.Join(err, pc.Close())
	}
	return pc, l, nil
}

// Dial implements platform.OS.
func (o *OS) Dial(ctx context.Context, link int, network string, to netip.AddrPort) (net.Conn, error) {
	o.m.mu.Lock()
	links, noIPv4 := o.m.network.Links, o.m.noIPv4
	o.m.mu.Unlock()
	reachable := to.Addr().IsLoopback() || len(links) > 0 && (link == 0 || slices.ContainsFunc(links, func(l platform.Link) bool { return l.Index == link }))
	if !reachable || noIPv4 && to.Addr().Is4() && !to.Addr().IsLoopback() {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("network is unreachable")}
	}
	return o.m.Net.Dial(ctx, network, o.m.Addr, to)
}

const seal = "sealed:"

// Seal implements platform.OS: it changes the bytes, so that a test finds a secret that
// was written without it.
func (o *OS) Seal(plain []byte) ([]byte, error) {
	out := []byte(seal)
	for _, b := range plain {
		out = append(out, b^0x5a)
	}
	return out, nil
}

// Open implements platform.OS.
func (o *OS) Open(sealed []byte) ([]byte, error) {
	rest, ok := strings.CutPrefix(string(sealed), seal)
	if !ok {
		return nil, errors.New("fake: not sealed")
	}
	out := []byte(rest)
	for i := range out {
		out[i] ^= 0x5a
	}
	return out, nil
}

// MachineID implements platform.OS.
func (o *OS) MachineID() (string, error) {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	if o.m.id == "" {
		return "", errors.New("this machine does not tell its identity")
	}
	return o.m.id, nil
}

// Facts implements platform.OS.
func (o *OS) Facts() platform.Facts {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	return o.m.facts
}

// InstallProgram implements platform.OS.
func (o *OS) InstallProgram(string) (string, error) {
	return "/opt/kudurru-agent/bin/kudurru-agent", nil
}

// PrepareState implements platform.OS.
func (o *OS) PrepareState() error { return nil }

// Findings implements platform.OS.
func (o *OS) Findings(context.Context) []platform.Finding {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	out := slices.Clone(o.m.findings)
	if o.m.hijack != "" {
		out = append(out, platform.Finding{Code: platform.FindingLoopbackBlocked, Severity: platform.SeverityError, Message: o.m.hijack + " takes the queries.", Program: o.m.hijack})
	}
	return out
}

// Close implements platform.OS.
func (o *OS) Close() error {
	o.once.Do(func() {
		o.m.mu.Lock()
		delete(o.m.open, o)
		o.m.mu.Unlock()
		close(o.done)
	})
	return nil
}
