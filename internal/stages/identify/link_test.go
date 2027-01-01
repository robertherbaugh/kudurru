package identify

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/clientlink"
	"github.com/robertherbaugh/kudurru/internal/inventory"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
)

// fakeNeighbors maps an address to its MAC, for both families. An address with
// the prefix "quiet " is found only by asking for it.
type fakeNeighbors map[string]string

func (f fakeNeighbors) Lookup(addr netip.Addr, at time.Time) (string, []netip.Addr) {
	mac := f[addr.String()]
	return mac, f.IPv4s(mac, at)
}

func (f fakeNeighbors) IPv4s(mac string, _ time.Time) []netip.Addr {
	var out []netip.Addr
	for s, m := range f {
		if a, err := netip.ParseAddr(s); err == nil && m == mac && mac != "" && a.Is4() {
			out = append(out, a)
		}
	}
	return out
}

func (f fakeNeighbors) Resolve(mac string, candidates []netip.Addr, _ time.Time) []netip.Addr {
	var out []netip.Addr
	for _, a := range candidates {
		if f["quiet "+a.String()] == mac {
			out = append(out, a)
		}
	}
	return out
}

// TestDeviceKeepsItsGroupOnIPv6 asks as each device over IPv4 and over IPv6
// (D467). want6 is set only where IPv6 is different by design.
func TestDeviceKeepsItsGroupOnIPv6(t *testing.T) {
	now := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	mac := func(n string) string { return "02:00:00:00:00:" + n }
	inv := inventory.New(func() time.Time { return now })
	if err := inv.Replace("unifi", 1, []inventory.Client{
		{ID: "granted", IPs: []netip.Addr{netip.MustParseAddr("192.0.2.20")}, MACs: []string{mac("20")}, Hostname: "granted.lan", Tags: []string{"device_pc"}, ObservedAt: now, ExpiresAt: now.Add(time.Hour)},
		{ID: "named", IPs: []netip.Addr{netip.MustParseAddr("192.0.2.21")}, MACs: []string{mac("21")}, Hostname: "named.lan", ObservedAt: now, ExpiresAt: now.Add(time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	group := func(name string, matchers ...v1alpha1.ClientMatcher) *v1alpha1.ClientGroup {
		return &v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("u-" + name)}, Spec: v1alpha1.ClientGroupSpec{Clients: matchers}}
	}
	ix := policy.Build(policy.Input{ClientGroups: []*v1alpha1.ClientGroup{
		group("default", v1alpha1.ClientMatcher{CIDR: "0.0.0.0/0"}, v1alpha1.ClientMatcher{CIDR: "::/0"}),
		group("exact", v1alpha1.ClientMatcher{IP: "192.0.2.10"}, v1alpha1.ClientMatcher{IP: "192.0.2.11"}),
		group("kids", v1alpha1.ClientMatcher{CIDR: "192.0.2.128/25"}),
		group("lan6", v1alpha1.ClientMatcher{CIDR: "fd00:6::/64"}),
		group("own6", v1alpha1.ClientMatcher{IP: "fd00::66"}),
		group("leased", v1alpha1.ClientMatcher{MAC: mac("12")}),
		group("named", v1alpha1.ClientMatcher{Hostname: "named.lan"}),
		group("dhcpname", v1alpha1.ClientMatcher{Hostname: "pad.dhcp.lan"}),
		group("granted"),
	}, MACGrants: []policy.MACGrant{{Group: "granted", GroupUID: "u-granted", MAC: mac("20"), Source: "unifi", ExpiresAt: now.Add(time.Hour)}}}, policy.Options{Inventory: true})

	st := New(policy.Static{Idx: ix}, func() time.Time { return now })
	st.CaptureInventory = func(*pipeline.Request) (*inventory.Snapshot, error) { return inv.Snapshot(), nil }
	st.LeaseMACs = &leaseMACs{macs: map[netip.Addr]string{netip.MustParseAddr("192.0.2.12"): mac("12")}, until: now.Add(time.Hour)}
	st.Hostnames = fallbackNames(func(a netip.Addr) []string {
		if a == netip.MustParseAddr("192.0.2.13") {
			return []string{"pad.dhcp.lan"}
		}
		return nil
	})
	st.Link = &clientlink.Linker{Neighbors: fakeNeighbors{
		"192.0.2.10": mac("10"), "fd00::10": mac("10"), "fd00:6::10": mac("10"),
		"quiet 192.0.2.11": mac("11"), "fd00::11": mac("11"),
		"192.0.2.140": mac("40"), "fd00::40": mac("40"), "fd00:6::40": mac("40"), "fd00::66": mac("40"),
		"192.0.2.12": mac("12"), "fd00::12": mac("12"),
		"192.0.2.13": mac("13"), "fd00::13": mac("13"),
		"fd00::20": mac("20"), "fd00::21": mac("21"),
		"192.0.2.30": mac("30"), "fd00::30": mac("30"), "fd00:6::30": mac("30"),
		// A repeater shows one MAC for a child's and a parent's device.
		"192.0.2.150": mac("50"), "192.0.2.50": mac("50"), "fd00::50": mac("50"),
		// Two addresses of one device in one group.
		"192.0.2.160": mac("60"), "192.0.2.161": mac("60"), "fd00::60": mac("60"),
	}}
	ask := func(addr string) pipeline.Client {
		t.Helper()
		req := &pipeline.Request{Received: now, Client: pipeline.Client{Addr: netip.AddrPortFrom(netip.MustParseAddr(addr), 53)}}
		if _, err := st.Serve(req, func(*pipeline.Request) (*pipeline.Response, error) { return nil, nil }); err != nil {
			t.Fatal(err)
		}
		return req.Client
	}
	for _, c := range []struct{ name, v4, v6, want, want6 string }{
		{name: "exact address", v4: "192.0.2.10", v6: "fd00::10", want: "exact"},
		{name: "exact address not used with this host yet", v4: "192.0.2.11", v6: "fd00::11", want: "exact"},
		{name: "range", v4: "192.0.2.140", v6: "fd00::40", want: "kids"},
		{name: "range, with a group for the IPv6 network", v4: "192.0.2.140", v6: "fd00:6::40", want: "kids"},
		{name: "exact address, with a group for the IPv6 network", v4: "192.0.2.10", v6: "fd00:6::10", want: "exact"},
		{name: "MAC of a lease", v4: "192.0.2.12", v6: "fd00::12", want: "leased"},
		{name: "name of a lease", v4: "192.0.2.13", v6: "fd00::13", want: "dhcpname"},
		{name: "integration group", v4: "192.0.2.20", v6: "fd00::20", want: "granted"},
		{name: "integration name", v4: "192.0.2.21", v6: "fd00::21", want: "named"},
		{name: "no group", v4: "192.0.2.30", v6: "fd00::30", want: "default"},
		{name: "two addresses in one group", v4: "192.0.2.161", v6: "fd00::60", want: "kids"},
		{name: "own exact IPv6 address is stronger", v4: "192.0.2.140", v6: "fd00::66", want: "kids", want6: "own6"},
		{name: "IPv6 range without a group on IPv4", v4: "192.0.2.30", v6: "fd00:6::30", want: "default", want6: "lan6"},
		{name: "one MAC for devices of different groups", v4: "192.0.2.150", v6: "fd00::50", want: "kids", want6: "default"},
		{name: "unknown device", v4: "192.0.2.99", v6: "fd00::99", want: "default"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.want6 == "" {
				c.want6 = c.want
			}
			if got := ask(c.v4).GroupIDs; !slices.Equal(got, []string{c.want}) {
				t.Errorf("IPv4: %v, want %s", got, c.want)
			}
			if got := ask(c.v6).GroupIDs; !slices.Equal(got, []string{c.want6}) {
				t.Errorf("IPv6: %v, want %s", got, c.want6)
			}
		})
	}
	// Rules with $client=name and $ctag see the same device too.
	if c4, c6 := ask("192.0.2.20"), ask("fd00::20"); !slices.Equal(c4.Names, c6.Names) || !slices.Equal(c4.Tags, c6.Tags) || c4.InventorySource != c6.InventorySource || len(c6.Tags) == 0 {
		t.Errorf("identity differs: %+v and %+v", c4, c6)
	}
	// Off: an IPv6 client is matched by its own address only.
	st.Link = nil
	if got := ask("fd00::10").GroupIDs; !slices.Equal(got, []string{"default"}) {
		t.Errorf("link off: %v", got)
	}
}

// TestLinkWithoutAnIndexFirst: a request captured before an index existed is
// still linked by the call that identifies it.
func TestLinkWithoutAnIndexFirst(t *testing.T) {
	now := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	st := New(nil, func() time.Time { return now })
	st.Link = &clientlink.Linker{Neighbors: fakeNeighbors{"10.0.20.5": "02:00:00:00:00:05", "fd00::5": "02:00:00:00:00:05"}}
	req := &pipeline.Request{Received: now, Client: pipeline.Client{Addr: netip.MustParseAddrPort("[fd00::5]:1")}}
	next := func(*pipeline.Request) (*pipeline.Response, error) { return nil, nil }
	if _, err := st.Serve(req, next); err != nil || req.Client.GroupIDs != nil {
		t.Fatal(err, req.Client.GroupIDs)
	}
	st.src = policy.Static{Idx: index()}
	if _, err := st.Serve(req, next); err != nil || !slices.Equal(req.Client.GroupIDs, []string{"default/kids"}) {
		t.Fatal(err, req.Client.GroupIDs)
	}
}
