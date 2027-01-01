package inventory

import (
	"net/netip"
	"slices"
	"testing"
	"time"
)

// TestIPv4sOfMAC: only addresses that Lookup assigns to the device count, in a
// replaced and in a restored snapshot.
func TestIPv4sOfMAC(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	h := New(func() time.Time { return now })
	v4, v6, lost := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("192.0.2.2")
	const mac = "02:00:00:00:00:01"
	if err := h.Replace("unifi", 1, []Client{{ID: "a", MACs: []string{mac}, IPs: []netip.Addr{v4, v6, lost}, ObservedAt: now, ExpiresAt: now.Add(time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if err := h.Replace("other", 1, []Client{{ID: "b", MACs: []string{"02:00:00:00:00:02"}, IPs: []netip.Addr{lost}, ObservedAt: now, ExpiresAt: now.Add(time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	state, err := h.ExportState()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreState(state, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Snapshot{"replaced": h.Snapshot(), "restored": restored.Snapshot()} {
		if got := s.IPv4s(mac, now); !slices.Equal(got, []netip.Addr{v4}) {
			t.Errorf("%s: %v", name, got)
		}
		if got := s.IPv4s(mac, now.Add(time.Hour)); got != nil {
			t.Errorf("%s, expired: %v", name, got)
		}
	}
	if got := (*Snapshot)(nil).IPv4s(mac, now); got != nil {
		t.Errorf("nil snapshot: %v", got)
	}
}
