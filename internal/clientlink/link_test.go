package clientlink

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/inventory"
)

var t0 = time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)

func ip(s string) netip.Addr { return netip.MustParseAddr(s) }

func ips(ss ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range ss {
		out = append(out, ip(s))
	}
	return out
}

func entry(addr string, last byte, age time.Duration) neighbor {
	return neighbor{ip: ip(addr), mac: [6]byte{2, 0, 0, 0, 0, last}, age: age}
}

type kernel struct {
	mu      sync.Mutex
	entries []neighbor
	err     error
	reads   int
	now     time.Time
	// The connected networks: who answers a neighbor request, and after how
	// much waiting.
	answers map[netip.Addr]byte
	delay   time.Duration
	waited  time.Duration
	asked   []netip.Addr
}

func (k *kernel) neighbors() *Neighbors {
	n := NewNeighbors(nil)
	n.now = func() time.Time { k.mu.Lock(); defer k.mu.Unlock(); return k.now }
	n.read = func() ([]neighbor, error) {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.reads++
		entries := slices.Clone(k.entries)
		for _, a := range k.asked {
			if last, ok := k.answers[a]; ok && k.waited >= k.delay {
				entries = append(entries, entry(a.WithZone("").String(), last, 0))
			}
		}
		return entries, k.err
	}
	lan := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("fd00::/64")}
	n.onLink = func(a netip.Addr) bool {
		return a.Zone() == "eth0" || slices.ContainsFunc(lan, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	n.probe = func(addrs []netip.Addr) { k.mu.Lock(); defer k.mu.Unlock(); k.asked = append(k.asked, addrs...) }
	n.sleep = func(d time.Duration) { k.mu.Lock(); defer k.mu.Unlock(); k.waited += d }
	return n
}

// A device that knows the MAC of this host sends its first query from a new
// address without a neighbor request, so the kernel does not know it yet.
func TestNeighborsAskForANewAddress(t *testing.T) {
	linkLocal := ip("fe80::5").WithZone("eth0")
	k := &kernel{now: t0, delay: 5 * time.Millisecond, entries: []neighbor{entry("192.0.2.5", 5, 0)}, answers: map[netip.Addr]byte{ip("fd00::5"): 5, linkLocal: 5}}
	n := k.neighbors()
	for _, a := range []netip.Addr{ip("fd00::5"), linkLocal} {
		if mac, v4 := n.Lookup(a, t0); mac == "" || !slices.Equal(v4, ips("192.0.2.5")) {
			t.Errorf("%s: %q %v", a, mac, v4)
		}
	}
	if !slices.Equal(k.asked, []netip.Addr{ip("fd00::5"), linkLocal}) {
		t.Errorf("asked for %v", k.asked)
	}
	// Linker keeps the zone.
	k.asked, k.entries = nil, nil
	if got := (&Linker{Neighbors: k.neighbors()}).Link(linkLocal, nil, t0); got.MAC == "" {
		t.Error("the linker lost the zone")
	}
}

func TestNeighborsDoNotAskOrWaitForARemoteAddress(t *testing.T) {
	k := &kernel{now: t0}
	n := k.neighbors()
	n.Lookup(ip("2001:db8::1"), t0)
	if len(k.asked) != 0 || k.waited != 0 {
		t.Errorf("asked for %v and waited %s", k.asked, k.waited)
	}
}

// Clients behind a router do not use the tries of the local network.
func TestNeighborsRemoteClientsLeaveTheTries(t *testing.T) {
	k := &kernel{now: t0, entries: []neighbor{entry("192.0.2.5", 5, 0)}, answers: map[netip.Addr]byte{ip("fd00::5"): 5}}
	n := k.neighbors()
	for i := range 10 * maxDemand {
		n.Lookup(ip(fmt.Sprintf("2001:db8::%x", i+1)), t0)
	}
	if k.reads != 0 {
		t.Errorf("remote clients made %d reads of the kernel table", k.reads)
	}
	if mac, v4 := n.Lookup(ip("fd00::5"), t0); mac == "" || len(v4) != 1 {
		t.Errorf("local device after many remote clients: %q %v", mac, v4)
	}
}

func TestNetworkCache(t *testing.T) {
	now, reads := t0, 0
	c := networkCache{now: func() time.Time { return now }, read: func() *networks {
		reads++
		return newNetworks(nil, nil, []network{{netip.MustParsePrefix(fmt.Sprintf("fd00:%d::/64", reads)), true}})
	}}
	if !c.contains(ip("fd00:1::5")) || c.contains(ip("fd00:2::5")) || reads != 1 {
		t.Errorf("first networks, %d reads", reads)
	}
	if now = now.Add(pollInterval); !c.contains(ip("fd00:2::5")) || reads != 2 {
		t.Errorf("networks not read again, %d reads", reads)
	}
}

func TestNeighborsSilentDevice(t *testing.T) {
	k := &kernel{now: t0}
	n := k.neighbors()
	n.Lookup(ip("fd00::5"), t0)
	if k.waited != 100*time.Millisecond {
		t.Errorf("waited %s", k.waited)
	}
	// The time between tries doubles: 1 + 2 + 4 + ... seconds.
	for s := range 3600 {
		k.now = t0.Add(time.Duration(s) * time.Second)
		n.Lookup(ip("fd00::5"), k.now)
	}
	if got := len(k.asked); got < 10 || got > 16 {
		t.Errorf("%d tries in an hour", got)
	}
}

func TestNeighborsResolve(t *testing.T) {
	const mac = "02:00:00:00:00:05"
	k := &kernel{now: t0, entries: []neighbor{entry("192.0.2.9", 9, 0)}, answers: map[netip.Addr]byte{ip("192.0.2.5"): 5, ip("192.0.2.6"): 6}}
	n := k.neighbors()
	got := n.Resolve(mac, ips("192.0.2.5", "192.0.2.6", "192.0.2.9", "198.51.100.5"), t0)
	if !slices.Equal(got, ips("192.0.2.5")) {
		t.Fatalf("got %v", got)
	}
	// Not the known address and not the one on another network.
	if !slices.Equal(k.asked, ips("192.0.2.5", "192.0.2.6")) {
		t.Errorf("asked for %v", k.asked)
	}
	if n.Resolve(mac, ips("192.0.2.7"), t0); len(k.asked) != 2 {
		t.Error("asked again for a device that is known")
	}
	if got := n.Resolve("no MAC", ips("192.0.2.7"), t0); got != nil || len(k.asked) != 2 {
		t.Errorf("bad MAC: %v", got)
	}
}

// Requests without an answer fill the kernel table, which is small.
func TestNeighborsBoundRequests(t *testing.T) {
	k := &kernel{now: t0}
	n := k.neighbors()
	var all []netip.Addr
	for i := range 254 {
		all = append(all, ip(fmt.Sprintf("192.0.2.%d", i+1)))
	}
	for i := range 10 {
		n.Resolve(fmt.Sprintf("02:00:00:00:01:%02x", i), all, t0)
	}
	if len(k.asked) != maxAsked {
		t.Errorf("asked for %d addresses in a second, want %d", len(k.asked), maxAsked)
	}
}

// A list longer than the bound is asked for in parts, so each address has its
// turn.
func TestNeighborsResolveALongList(t *testing.T) {
	k := &kernel{now: t0, answers: map[netip.Addr]byte{ip("192.0.2.200"): 5}}
	n := k.neighbors()
	var all []netip.Addr
	for i := range 254 {
		all = append(all, ip(fmt.Sprintf("192.0.2.%d", i+1)))
	}
	var got []netip.Addr
	for s := range 3 {
		k.now = t0.Add(time.Duration(s) * minRetry)
		got = n.Resolve("02:00:00:00:00:05", all, k.now)
	}
	if !slices.Equal(got, ips("192.0.2.200")) {
		t.Errorf("got %v after asking for %d addresses", got, len(k.asked))
	}
}

// Queries that arrive together share one try, and none of them hangs.
func TestNeighborsShareATry(t *testing.T) {
	for range 200 {
		k := &kernel{now: t0, entries: []neighbor{entry("192.0.2.5", 5, 0)}, answers: map[netip.Addr]byte{ip("fd00::5"): 5}}
		n := k.neighbors()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if mac, _ := n.Lookup(ip("fd00::5"), t0); mac == "" {
					t.Error("not found")
				}
			})
		}
		wg.Wait()
		if len(k.asked) != 1 {
			t.Fatalf("asked %d times", len(k.asked))
		}
	}
}

func TestNeighborsFirstQueryReadsTheKernel(t *testing.T) {
	k := &kernel{now: t0, entries: []neighbor{entry("fd00::5", 5, 0), entry("192.0.2.5", 5, time.Hour)}}
	n := k.neighbors() // Run has not polled yet
	mac, v4 := n.Lookup(ip("fd00::5"), t0)
	if mac != "02:00:00:00:00:05" || !slices.Equal(v4, ips("192.0.2.5")) {
		t.Fatalf("first query: %q %v", mac, v4)
	}
	if n.Lookup(ip("fd00::5"), t0); k.reads != 1 {
		t.Fatalf("a known address read the kernel: %d", k.reads)
	}
	// Zones and IPv4-mapped forms name the same address.
	if mac, _ := n.Lookup(ip("fd00::5").WithZone("eth0"), t0); mac == "" {
		t.Error("zone not ignored")
	}
}

func TestNeighborsBoundTries(t *testing.T) {
	k := &kernel{now: t0}
	n := k.neighbors()
	for range 50 {
		n.Lookup(ip("fd00::1"), t0)
	}
	if len(k.asked) != 1 {
		t.Fatalf("one unknown address made %d requests in a second", len(k.asked))
	}
	for i := range 500 {
		n.Lookup(ip(fmt.Sprintf("fd00::1:%x", i)), t0)
	}
	if len(k.asked) != maxDemand {
		t.Fatalf("a flood made %d requests in a second, want %d", len(k.asked), maxDemand)
	}
	// The next second finds a device that appeared.
	k.now, k.entries = t0.Add(time.Second), []neighbor{entry("fd00::1", 1, 0)}
	if mac, _ := n.Lookup(ip("fd00::1"), k.now); mac == "" {
		t.Fatal("not retried")
	}
}

func TestNeighborsRetainAndReplace(t *testing.T) {
	k := &kernel{now: t0, entries: []neighbor{entry("fd00::5", 5, 0), entry("192.0.2.5", 5, 0)}}
	n := k.neighbors()
	n.Lookup(ip("fd00::5"), t0)
	poll := n.refresh

	// The kernel removes idle entries; the device keeps its identity for a day.
	k.entries, k.now = nil, t0.Add(time.Hour)
	poll()
	if mac, v4 := n.Lookup(ip("fd00::5"), k.now); mac == "" || len(v4) != 1 {
		t.Fatalf("idle device forgotten: %q %v", mac, v4)
	}
	// Another device takes the IPv4 address.
	k.entries = []neighbor{entry("192.0.2.5", 9, 0)}
	poll()
	if mac, v4 := n.Lookup(ip("fd00::5"), k.now); mac == "" || len(v4) != 0 {
		t.Fatalf("kept a reassigned address: %q %v", mac, v4)
	}
	k.now = t0.Add(retention + time.Second)
	if mac, _ := n.Lookup(ip("fd00::5"), k.now); mac != "" {
		t.Fatal("kept after the retention")
	}
	// A failed read keeps the last good copy.
	k.err = errors.New("read")
	poll()
	if got := n.IPv4s("02:00:00:00:00:09", k.now); len(got) != 1 {
		t.Fatalf("failed read dropped the table: %v", got)
	}
}

func TestNeighborsSeveralIPv4(t *testing.T) {
	for _, c := range []struct {
		name    string
		entries []neighbor
		want    []netip.Addr
	}{
		{"old address of a device that moved", []neighbor{entry("192.0.2.5", 5, time.Hour), entry("192.0.2.6", 5, time.Minute)}, ips("192.0.2.6")},
		{"two in use", []neighbor{entry("192.0.2.5", 5, time.Minute), entry("192.0.2.6", 5, 0)}, ips("192.0.2.5", "192.0.2.6")},
		{"only an old one", []neighbor{entry("192.0.2.5", 5, 9*time.Hour)}, ips("192.0.2.5")},
		{"one address on two interfaces", []neighbor{entry("192.0.2.5", 5, 0), entry("192.0.2.5", 7, 0)}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := &kernel{now: t0, entries: append(c.entries, entry("fd00::5", 5, 0))}
			if _, got := k.neighbors().Lookup(ip("fd00::5"), t0); !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestNeighborsUnsupportedSystem(t *testing.T) {
	k := &kernel{now: t0, err: errors.ErrUnsupported}
	n := k.neighbors()
	for i := range 5 {
		if mac, _ := n.Lookup(ip(fmt.Sprintf("fd00::%d", i+1)), t0); mac != "" {
			t.Fatal(mac)
		}
	}
	if k.reads != 1 {
		t.Fatalf("%d reads", k.reads)
	}
}

func TestNeighborsConcurrent(t *testing.T) {
	k := &kernel{now: t0, entries: []neighbor{entry("fd00::5", 5, 0), entry("192.0.2.5", 5, 0)}}
	n := k.neighbors()
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if mac, v4 := n.Lookup(ip("fd00::5"), t0); mac == "" || len(v4) != 1 {
				t.Errorf("concurrent first query: %q %v", mac, v4)
			}
		})
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := n.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkNeighborsLookup(b *testing.B) {
	k := &kernel{now: t0, entries: []neighbor{entry("fd00::5", 5, 0), entry("192.0.2.5", 5, 0)}}
	n := k.neighbors()
	a := ip("fd00::5")
	b.ReportAllocs()
	for b.Loop() {
		n.Lookup(a, t0)
	}
}

type leases map[string][]netip.Addr

func (l leases) LeaseAddresses(mac string, _ time.Time) []netip.Addr { return l[mac] }

func TestLink(t *testing.T) {
	now := t0
	inv := inventory.New(func() time.Time { return now })
	device := func(id, mac string, addrs ...string) inventory.Client {
		return inventory.Client{ID: id, MACs: []string{mac}, IPs: ips(addrs...), ObservedAt: now, ExpiresAt: now.Add(time.Hour)}
	}
	if err := inv.Replace("unifi", 1, []inventory.Client{
		device("tv", "02:00:00:00:00:07", "192.0.2.7"),
		device("nas", "02:00:00:00:00:08", "192.0.2.8", "2001:db8::8"),
	}); err != nil {
		t.Fatal(err)
	}
	k := &kernel{now: t0, entries: []neighbor{
		entry("fd00::5", 5, 0), entry("192.0.2.5", 5, 0),
		entry("fd00::6", 6, 0), entry("fd00::7", 7, 0),
		entry("2001:db8::8", 99, 0), // the inventory is stronger
		entry("fd00::a", 10, 0),
	}}
	for i := range maxIPv4 + 1 {
		k.entries = append(k.entries, entry(fmt.Sprintf("192.0.2.%d", 100+i), 10, 0))
	}
	l := &Linker{Neighbors: k.neighbors(), Leases: leases{"02:00:00:00:00:06": ips("192.0.2.6")}}
	for _, c := range []struct {
		name, addr, mac string
		ipv4            []netip.Addr
	}{
		{"neighbor table", "fd00::5", "02:00:00:00:00:05", ips("192.0.2.5")},
		{"lease of the MAC", "fd00::6", "02:00:00:00:00:06", ips("192.0.2.6")},
		{"inventory device of the MAC", "fd00::7", "02:00:00:00:00:07", ips("192.0.2.7")},
		{"inventory knows the address", "2001:db8::8", "", ips("192.0.2.8")},
		{"a router with many addresses", "fd00::a", "02:00:00:00:00:0a", nil},
		{"unknown", "fd00::ff", "", nil},
		{"IPv4 client", "192.0.2.5", "", nil},
		{"IPv4-mapped client", "::ffff:192.0.2.5", "", nil},
		{"loopback", "::1", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := l.Link(ip(c.addr), inv.Snapshot(), t0)
			if got.MAC != c.mac || !slices.Equal(got.IPv4, c.ipv4) {
				t.Errorf("got %+v, want %s %v", got, c.mac, c.ipv4)
			}
		})
	}
	if got := (*Linker)(nil).Link(ip("fd00::5"), nil, t0); got.MAC != "" || got.IPv4 != nil {
		t.Errorf("nil linker: %+v", got)
	}
	if got := (&Linker{}).Link(ip("fd00::5"), nil, t0); got.MAC != "" || got.IPv4 != nil {
		t.Errorf("no sources: %+v", got)
	}
}
