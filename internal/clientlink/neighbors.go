package clientlink

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const (
	// pollInterval refreshes the copy of the kernel table.
	pollInterval = 10 * time.Second
	// retention keeps an entry that the kernel has removed. The kernel removes
	// idle entries after a minute when it has more than 128.
	retention = 24 * time.Hour
	// maxRetained bounds the entries kept; those in the kernel always are.
	maxRetained = 16384
	// staleAfter drops an IPv4 address with much older evidence than the newest
	// one of the same MAC: the device has a new address.
	staleAfter = 10 * time.Minute
	// A query of an unknown device reads the kernel table at once, so that its
	// first answer already follows its group. A device that stays unknown is
	// tried again after minRetry, then after twice the time, up to maxRetry.
	// maxDemand bounds the tries of all devices in a second.
	minRetry    = time.Second
	maxRetry    = 10 * time.Minute
	maxDemand   = 20
	maxAttempts = 4096
	// maxAsked bounds the addresses asked for in a second. Each one that does
	// not answer stays in the kernel table for about 3 seconds, and that table
	// has room for 1024 entries by default.
	maxAsked    = 128
	discardPort = 9
)

// answerSteps are the waits for the answer to a neighbor request, 100 ms in
// total. A query can wait for two: its IPv6 address, then its IPv4 address. A device that has just sent a query answers in a few milliseconds.
var answerSteps = []time.Duration{2 * time.Millisecond, 5 * time.Millisecond, 13 * time.Millisecond, 30 * time.Millisecond, 50 * time.Millisecond}

// neighbor is one usable entry of the kernel table.
type neighbor struct {
	ip  netip.Addr
	mac [6]byte
	// age is the time since the kernel last had evidence for the entry.
	age time.Duration
}

type observation struct {
	mac [6]byte
	// evidence is when the kernel last confirmed the entry, held when the
	// kernel last had it.
	evidence, held time.Time
}

// table is immutable.
type table struct {
	byIP map[netip.Addr]observation
	ipv4 map[[6]byte][]netip.Addr
}

// Neighbors is a copy of the IPv6 and ARP neighbor table of this host. The
// query path reads memory. Only an unknown device on a directly connected
// network makes a query wait, for its answer to a neighbor request.
type Neighbors struct {
	read   func() ([]neighbor, error)
	onLink func(netip.Addr) bool // on a connected network with MAC addresses
	probe  func([]netip.Addr)    // makes the kernel resolve the addresses
	sleep  func(time.Duration)
	now    func() time.Time
	logger *slog.Logger

	current atomic.Pointer[table]

	mu          sync.Mutex // everything below, and the writes of current
	unavailable bool
	attempts    map[attemptKey]*attempt
	window      time.Time
	demand      int
	asked       int
	lastAsked   netip.Addr // where a part of a long list ended
}

// attemptKey is an IPv6 address or a MAC address.
type attemptKey struct {
	addr netip.Addr
	mac  [6]byte
}

type attempt struct {
	next time.Time
	wait time.Duration
	done chan struct{} // closed when it ends; nil afterward
}

// NewNeighbors returns the table of this host. Run keeps it current.
func NewNeighbors(logger *slog.Logger) *Neighbors {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Neighbors{read: readNeighbors, onLink: (&networkCache{read: readNetworks, now: time.Now}).contains, probe: probe, sleep: time.Sleep, now: time.Now, logger: logger, attempts: map[attemptKey]*attempt{}}
}

// Run refreshes the table until ctx ends.
func (n *Neighbors) Run(ctx context.Context) error {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		n.refresh()
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// Lookup implements NeighborSource.
func (n *Neighbors) Lookup(addr netip.Addr, at time.Time) (mac string, ipv4 []netip.Addr) {
	target := addr.Unmap() // with its zone, which a link-local address needs
	addr = target.WithZone("")
	read := func() bool {
		mac, ipv4 = n.current.Load().lookup(addr, at)
		return mac != ""
	}
	if read() && len(ipv4) > 0 {
		return mac, ipv4
	}
	if mac == "" && !n.onLink(target) {
		// Behind a router: never in the table, and the tries are for devices
		// that can be found.
		return "", nil
	}
	n.try(attemptKey{addr: addr}, func() bool {
		n.refresh()
		if !read() {
			// The kernel resolves a new address only when it sends the answer.
			n.ask([]netip.Addr{target}, read)
		}
		return mac != "" && len(ipv4) > 0
	})
	read()
	return mac, ipv4
}

// Resolve implements NeighborSource.
func (n *Neighbors) Resolve(mac string, candidates []netip.Addr, at time.Time) (ipv4 []netip.Addr) {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return nil
	}
	key := attemptKey{mac: [6]byte(hw)}
	read := func() bool {
		ipv4 = n.current.Load().addresses(key.mac, at)
		return len(ipv4) > 0
	}
	if read() {
		return ipv4
	}
	n.try(key, func() bool {
		n.refresh()
		if read() {
			return true
		}
		var unknown []netip.Addr
		for _, a := range candidates {
			if a.Is4() && !n.current.Load().has(a) && n.onLink(a) {
				unknown = append(unknown, a)
			}
		}
		if len(unknown) > 0 {
			n.ask(unknown, read)
		}
		return len(ipv4) > 0
	})
	read()
	return ipv4
}

// ask makes the kernel resolve addrs and waits until found or the last step.
// When it can ask for a part of addrs only, the next call continues after it.
// addrs is sorted.
func (n *Neighbors) ask(addrs []netip.Addr, found func() bool) {
	n.mu.Lock()
	if room := maxAsked - n.asked; len(addrs) > room {
		next := max(0, slices.IndexFunc(addrs, n.lastAsked.Less))
		addrs = slices.Concat(addrs[next:], addrs[:next])[:room]
		if room > 0 {
			n.lastAsked = addrs[room-1]
		}
	}
	n.asked += len(addrs)
	n.mu.Unlock()
	if len(addrs) == 0 {
		return
	}
	n.probe(addrs)
	for _, d := range answerSteps {
		n.sleep(d)
		n.refresh()
		if found() {
			return
		}
	}
}

// try runs fn, which reports success, unless the last try for key is too
// recent. Concurrent queries of one device share a try.
func (n *Neighbors) try(key attemptKey, fn func() bool) {
	n.mu.Lock()
	a, now := n.attempts[key], n.now()
	if a != nil && a.done != nil {
		running := a.done // the owner clears the field
		n.mu.Unlock()
		<-running
		return
	}
	if n.unavailable || a != nil && now.Before(a.next) || !n.admit(now) {
		n.mu.Unlock()
		return
	}
	wait := minRetry
	if a != nil {
		wait = min(2*a.wait, maxRetry)
	}
	done := make(chan struct{})
	a = &attempt{next: now.Add(wait), wait: wait, done: done}
	n.attempts[key] = a
	n.mu.Unlock()

	success := false
	defer func() {
		n.mu.Lock()
		a.done = nil
		if success {
			delete(n.attempts, key)
		}
		n.mu.Unlock()
		close(done)
	}()
	success = fn()
}

// admit applies the bounds of all devices. The caller holds mu.
func (n *Neighbors) admit(now time.Time) bool {
	if now.Sub(n.window) >= time.Second {
		n.window, n.demand, n.asked = now, 0, 0
	}
	if n.demand >= maxDemand {
		return false
	}
	n.demand++
	if len(n.attempts) >= maxAttempts {
		for key, a := range n.attempts {
			if a.done == nil {
				delete(n.attempts, key)
			}
		}
	}
	return true
}

// IPv4s implements NeighborSource.
func (n *Neighbors) IPv4s(mac string, at time.Time) []netip.Addr {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return nil
	}
	return n.current.Load().addresses([6]byte(hw), at)
}

func (t *table) lookup(addr netip.Addr, at time.Time) (string, []netip.Addr) {
	if t == nil {
		return "", nil
	}
	o, ok := t.byIP[addr]
	if !ok || at.Sub(o.held) > retention {
		return "", nil
	}
	return net.HardwareAddr(o.mac[:]).String(), t.addresses(o.mac, at)
}

func (t *table) addresses(mac [6]byte, at time.Time) []netip.Addr {
	if t == nil {
		return nil
	}
	var newest time.Time
	for _, a := range t.ipv4[mac] {
		if o := t.byIP[a]; at.Sub(o.held) <= retention && o.evidence.After(newest) {
			newest = o.evidence
		}
	}
	var out []netip.Addr
	for _, a := range t.ipv4[mac] {
		if o := t.byIP[a]; at.Sub(o.held) <= retention && newest.Sub(o.evidence) <= staleAfter {
			out = append(out, a)
		}
	}
	return out
}

// has reports whether the kernel or the copy knows the address.
func (t *table) has(addr netip.Addr) bool {
	if t == nil {
		return false
	}
	_, ok := t.byIP[addr]
	return ok
}

// refresh replaces the copy.
func (n *Neighbors) refresh() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.unavailable {
		return
	}
	entries, err := n.read()
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			n.unavailable = true
			n.logger.Info("the neighbor table is not available on this system; IPv6 clients are linked through DHCP leases and integrations only")
			return
		}
		n.logger.Debug("read the neighbor table", "err", err)
		return
	}
	n.current.Store(merge(n.current.Load(), entries, n.now()))
}

func merge(old *table, entries []neighbor, now time.Time) *table {
	next := &table{byIP: make(map[netip.Addr]observation, len(entries)), ipv4: map[[6]byte][]netip.Addr{}}
	conflict := map[netip.Addr]bool{}
	for _, e := range entries {
		o := observation{mac: e.mac, evidence: now.Add(-max(e.age, 0)), held: now}
		if prev, ok := next.byIP[e.ip]; ok {
			if prev.mac != o.mac {
				conflict[e.ip] = true // the same address on two interfaces
				continue
			}
			if prev.evidence.After(o.evidence) {
				o.evidence = prev.evidence
			}
		}
		next.byIP[e.ip] = o
	}
	for ip := range conflict {
		delete(next.byIP, ip)
	}
	if old != nil {
		for ip, o := range old.byIP {
			if len(next.byIP) >= maxRetained {
				break
			}
			if _, ok := next.byIP[ip]; !ok && !conflict[ip] && now.Sub(o.held) <= retention {
				next.byIP[ip] = o
			}
		}
	}
	for ip, o := range next.byIP {
		if ip.Is4() {
			next.ipv4[o.mac] = append(next.ipv4[o.mac], ip)
		}
	}
	for _, addrs := range next.ipv4 {
		slices.SortFunc(addrs, netip.Addr.Compare)
	}
	return next
}

// usable refuses addresses and MACs that do not name one device.
func usable(ip netip.Addr, mac []byte) bool {
	return ip.IsValid() && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast() &&
		len(mac) == 6 && mac[0]&1 == 0 && !bytes.Equal(mac, make([]byte, 6))
}

// probe sends an empty datagram to the discard port of each address, which
// makes the kernel send a neighbor request without a privilege. With a hop
// limit of 1 it cannot leave the network.
func probe(addrs []netip.Addr) {
	var c4, c6 net.PacketConn
	defer func() {
		for _, c := range []net.PacketConn{c4, c6} {
			if c != nil {
				_ = c.Close()
			}
		}
	}()
	for _, a := range addrs {
		conn, network := &c6, "udp6"
		if a.Is4() {
			conn, network = &c4, "udp4"
		}
		if *conn == nil {
			c, err := net.ListenPacket(network, ":0")
			if err != nil {
				continue
			}
			if a.Is4() {
				err = ipv4.NewPacketConn(c).SetTTL(1)
			} else {
				err = ipv6.NewPacketConn(c).SetHopLimit(1)
			}
			if err != nil {
				_ = c.Close()
				continue
			}
			*conn = c
		}
		_, _ = (*conn).WriteTo(nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(a, discardPort)))
	}
}
