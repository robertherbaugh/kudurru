package oslinux

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// resolver is systemd-resolved, as far as the adapter needs it.
type resolver interface {
	// state returns the DNS servers and domains by the index of their link; 0 is the whole
	// system. It returns errNoResolved when systemd-resolved does not run.
	state(ctx context.Context) (map[int]linkDNS, error)
	// steer sets everything of the agent's own link.
	steer(ctx context.Context, index int, stub netip.AddrPort, domains []domain) error
	// setDomains replaces the domains of another link. It returns errManaged for a link
	// that belongs to systemd-networkd.
	setDomains(ctx context.Context, index int, domains []domain) error
	flush(ctx context.Context) error
}

var (
	errNoResolved = errors.New("systemd-resolved does not run")
	errManaged    = errors.New("systemd-networkd manages the DNS settings of this link")
)

const (
	resolveName   = "org.freedesktop.resolve1"
	resolvePath   = dbus.ObjectPath("/org/freedesktop/resolve1")
	resolveCall   = resolveName + ".Manager."
	networkName   = "org.freedesktop.NetworkManager"
	networkDNS    = dbus.ObjectPath("/org/freedesktop/NetworkManager/DnsManager")
	networkDNSIf  = networkName + ".DnsManager"
	loginPath     = dbus.ObjectPath("/org/freedesktop/login1")
	loginName     = "org.freedesktop.login1"
	loginIf       = loginName + ".Manager"
	busIf         = "org.freedesktop.DBus"
	propertiesIf  = busIf + ".Properties"
	callTimeout   = 5 * time.Second
	signalsAtMost = 64
)

// bus is the system bus. A connection that is lost is opened again by the next call.
type bus struct {
	mu   sync.Mutex
	conn *dbus.Conn
	lost chan struct{} // closed with conn
}

func (b *bus) open(ctx context.Context) (*dbus.Conn, <-chan struct{}, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil && b.conn.Connected() {
		return b.conn, b.lost, nil
	}
	c, err := dbus.ConnectSystemBus(dbus.WithContext(context.WithoutCancel(ctx)))
	if err != nil {
		return nil, nil, err
	}
	lost := make(chan struct{})
	go func() { <-c.Context().Done(); close(lost) }()
	b.conn, b.lost = c, lost
	return c, lost, nil
}

func (b *bus) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		_ = b.conn.Close()
		b.conn = nil
	}
}

// call never starts a program: a service that does not run is not there.
func (b *bus) call(ctx context.Context, name string, path dbus.ObjectPath, method string, out any, args ...any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	c, _, err := b.open(ctx)
	if err != nil {
		return err
	}
	call := c.Object(name, path).CallWithContext(ctx, method, dbus.FlagNoAutoStart, args...)
	if call.Err != nil || out == nil {
		return call.Err
	}
	return call.Store(out)
}

func (b *bus) running(ctx context.Context, name string) bool {
	has := false
	err := b.call(ctx, busIf, "/org/freedesktop/DBus", busIf+".NameHasOwner", &has, name)
	return err == nil && has
}

func (b *bus) properties(ctx context.Context, name string, path dbus.ObjectPath, iface string) (map[string]dbus.Variant, error) {
	var out map[string]dbus.Variant
	err := b.call(ctx, name, path, propertiesIf+".GetAll", &out, iface)
	return out, err
}

// The forms of systemd-resolved on the bus.
type (
	busServer struct {
		Index   int32
		Family  int32
		Address []byte
	}
	busServerEx struct {
		Index   int32
		Family  int32
		Address []byte
		Port    uint16
		Name    string
	}
	busDomain struct {
		Index int32
		Name  string
		Route bool
	}
	busAddress struct {
		Family  int32
		Address []byte
	}
	busLinkDomain struct {
		Name  string
		Route bool
	}
)

func (b *bus) state(ctx context.Context) (map[int]linkDNS, error) {
	if !b.running(ctx, resolveName) {
		return nil, errNoResolved
	}
	p, err := b.properties(ctx, resolveName, resolvePath, resolveName+".Manager")
	if err != nil {
		return nil, fmt.Errorf("systemd-resolved: %w", err)
	}
	out := map[int]linkDNS{}
	server := func(index int32, address []byte, port uint16) {
		a, ok := netip.AddrFromSlice(address)
		if !ok || !usable(a) {
			return
		}
		if port == 0 {
			port = dnsPort
		}
		d := out[int(index)]
		if s := netip.AddrPortFrom(a.Unmap(), port); !slices.Contains(d.servers, s) {
			d.servers = append(d.servers, s)
		}
		out[int(index)] = d
	}
	var servers []busServerEx
	if v, ok := p["DNSEx"]; ok && v.Store(&servers) == nil {
		for _, s := range servers {
			server(s.Index, s.Address, s.Port)
		}
	} else {
		var older []busServer
		if v, ok := p["DNS"]; ok {
			if err := v.Store(&older); err != nil {
				return nil, fmt.Errorf("systemd-resolved: %w", err)
			}
		}
		for _, s := range older {
			server(s.Index, s.Address, 0)
		}
	}
	var domains []busDomain
	if v, ok := p["Domains"]; ok {
		if err := v.Store(&domains); err != nil {
			return nil, fmt.Errorf("systemd-resolved: %w", err)
		}
	}
	for _, s := range domains {
		if name, ok := parseDomain(s.Name); ok {
			d := out[int(s.Index)]
			d.domains = append(d.domains, domain{Name: name, Route: s.Route || name == ""})
			out[int(s.Index)] = d
		}
	}
	return out, nil
}

func (b *bus) resolve1(ctx context.Context, method string, args ...any) error {
	err := b.call(ctx, resolveName, resolvePath, resolveCall+method, nil, args...)
	if e := (dbus.Error{}); errors.As(err, &e) && e.Name == resolveName+".LinkBusy" {
		return errManaged
	}
	if err != nil {
		return fmt.Errorf("systemd-resolved, %s: %w", method, err)
	}
	return nil
}

func onBus(domains []domain) []busLinkDomain {
	out := []busLinkDomain{}
	for _, d := range domains {
		if d.Name == "" {
			d.Name = "."
		}
		out = append(out, busLinkDomain(d))
	}
	return out
}

func (b *bus) steer(ctx context.Context, index int, stub netip.AddrPort, domains []domain) error {
	i, address := int32(index), stub.Addr().AsSlice() //nolint:gosec // G115: the index of a link has 31 bits
	for _, s := range []struct {
		method string
		value  any
	}{
		// What the network's DNS could still answer beside the stub goes first.
		{"SetLinkLLMNR", "no"}, {"SetLinkMulticastDNS", "no"}, {"SetLinkDNSOverTLS", "no"}, {"SetLinkDNSSEC", "no"},
		{"SetLinkDNS", []busAddress{{Family: unix.AF_INET, Address: address}}},
		{"SetLinkDefaultRoute", true},
		{"SetLinkDomains", onBus(domains)},
	} {
		if err := b.known(ctx, func() error { return b.resolve1(ctx, s.method, i, s.value) }); err != nil {
			return err
		}
	}
	return nil
}

// known repeats a call about a link that systemd-resolved has not heard of yet: the kernel
// tells it about a new one a moment later.
func (b *bus) known(ctx context.Context, call func() error) error {
	for left := 20; ; left-- {
		err := call()
		if e := (dbus.Error{}); left == 0 || !errors.As(err, &e) || e.Name != resolveName+".NoSuchLink" || !wait(ctx, 50*time.Millisecond) {
			return err
		}
	}
}

func (b *bus) setDomains(ctx context.Context, index int, domains []domain) error {
	return b.resolve1(ctx, "SetLinkDomains", int32(index), onBus(domains)) //nolint:gosec // G115: the index of a link has 31 bits
}

func (b *bus) flush(ctx context.Context) error {
	if !b.running(ctx, resolveName) {
		return nil
	}
	return b.resolve1(ctx, "FlushCaches")
}

// managed is the DNS list of NetworkManager: by the name of the link, "" for entries that
// belong to none, and the links that it calls a VPN. ok is false when it does not run.
func (b *bus) managed(ctx context.Context) (byLink map[string]linkDNS, vpn map[string]bool, ok bool) {
	if !b.running(ctx, networkName) {
		return nil, nil, false
	}
	p, err := b.properties(ctx, networkName, networkDNS, networkDNSIf)
	if err != nil {
		return nil, nil, false
	}
	var entries []map[string]dbus.Variant
	if v, found := p["Configuration"]; !found || v.Store(&entries) != nil {
		return nil, nil, false
	}
	byLink, vpn = map[string]linkDNS{}, map[string]bool{}
	for _, e := range entries {
		var servers, domains []string
		var link string
		var tunnel bool
		for key, to := range map[string]any{"nameservers": &servers, "domains": &domains, "interface": &link, "vpn": &tunnel} {
			if v, found := e[key]; found {
				_ = v.Store(to) // another type than expected leaves the zero value
			}
		}
		d := byLink[link]
		for _, s := range servers {
			if a, ok := parseServer(s); ok && !slices.Contains(d.servers, a) {
				d.servers = append(d.servers, a)
			}
		}
		for _, s := range domains {
			name, route := s, false
			if len(s) > 1 && s[0] == '~' {
				name, route = s[1:], true
			}
			if name, ok := parseDomain(name); ok {
				d.domains = append(d.domains, domain{Name: name, Route: route || name == ""})
			}
		}
		byLink[link] = d
		if tunnel && link != "" {
			vpn[link] = true
		}
	}
	return byLink, vpn, true
}

// owner is the unique name behind a well-known one. Every user may send a signal to this
// process with any path and interface, so what matters is who sent it.
func (b *bus) owner(ctx context.Context, name string) string {
	owner := ""
	if b.call(ctx, busIf, "/org/freedesktop/DBus", busIf+".GetNameOwner", &owner, name) != nil {
		return "nobody"
	}
	return owner
}

// signals calls changed for everything on the bus that can mean another network, and woke
// after a sleep. It returns when the bus is gone or ctx ends.
func (b *bus) signals(ctx context.Context, changed, woke func()) error {
	c, lost, err := b.open(ctx)
	if err != nil {
		return err
	}
	for _, m := range [][]dbus.MatchOption{
		{dbus.WithMatchSender(busIf), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, resolveName)},
		{dbus.WithMatchSender(busIf), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, networkName)},
		{dbus.WithMatchSender(resolveName), dbus.WithMatchObjectPath(resolvePath), dbus.WithMatchInterface(propertiesIf)},
		{dbus.WithMatchSender(networkName), dbus.WithMatchObjectPath(networkDNS), dbus.WithMatchInterface(propertiesIf)},
		{dbus.WithMatchSender(loginName), dbus.WithMatchObjectPath(loginPath), dbus.WithMatchInterface(loginIf), dbus.WithMatchMember("PrepareForSleep")},
	} {
		if err := c.AddMatchSignalContext(ctx, m...); err != nil {
			return err
		}
	}
	ch := make(chan *dbus.Signal, signalsAtMost)
	c.Signal(ch)
	defer c.RemoveSignal(ch)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-lost:
			return errors.New("the system bus is gone")
		case s := <-ch:
			switch {
			case s == nil:
				return errors.New("the system bus is gone")
			case s.Name == loginIf+".PrepareForSleep":
				if len(s.Body) == 1 && b.owner(ctx, loginName) == s.Sender {
					if asleep, ok := s.Body[0].(bool); ok && !asleep {
						woke()
					}
				}
			default:
				changed()
			}
		}
	}
}
