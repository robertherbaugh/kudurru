package querylog

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	testclock "k8s.io/utils/clock/testing"
)

func TestIsDeviceName(t *testing.T) {
	for name, want := range map[string]bool{
		"device:danas-laptop": true, "device:": false, "": false, "danas-laptop": false, "10.0.0.1": false, "my-device:x": false,
	} {
		if got := IsDeviceName(name); got != want {
			t.Errorf("IsDeviceName(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestDevicePseudonym: an enrolled device keeps one pseudonym a day on every
// network, two devices behind one address have two, and no pseudonym or
// address of a device leads back to it. Other clients keep the pseudonym of
// their address.
func TestDevicePseudonym(t *testing.T) {
	fc := testclock.NewFakeClock(time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC))
	p, err := NewPrivacy(PrivacyOptions{Mode: PrivacyAnonymizeClient, Pseudonym: true, Clock: fc})
	if err != nil {
		t.Fatal(err)
	}
	apply := func(addr, name string) string {
		t.Helper()
		ev := &Event{Client: netip.MustParseAddr(addr), ClientName: name, Name: "a.example."}
		if !p.Apply(ev) || ev.Client.IsValid() || !strings.HasPrefix(ev.ClientName, PseudonymPrefix) || strings.Contains(ev.ClientName, "laptop") {
			t.Fatalf("%s from %s was logged as %q, %v", name, addr, ev.ClientName, ev.Client)
		}
		return ev.ClientName
	}
	home, away := apply("192.0.2.10", "device:danas-laptop"), apply("2001:db8::7", "device:danas-laptop")
	hidden := apply("0.0.0.0", "device:danas-laptop") // devices.recordAddress: false
	if home != away || home != hidden {
		t.Errorf("one device has the pseudonyms %q, %q and %q", home, away, hidden)
	}
	if other := apply("192.0.2.10", "device:sams-laptop"); other == home {
		t.Error("two devices behind one address share a pseudonym")
	}
	addr := netip.MustParseAddr("192.0.2.10")
	if plain := apply("192.0.2.10", "tablet"); plain == home || plain != p.Pseudonym(addr) || plain != apply("192.0.2.10", "") {
		t.Errorf("a client without enrollment has the pseudonym %q, want that of its address %q", plain, p.Pseudonym(addr))
	}
	fc.Step(24 * time.Hour)
	if next := apply("192.0.2.10", "device:danas-laptop"); next == home {
		t.Error("the pseudonym survived the day")
	}

	// Truncation drops the name, as for every client.
	prefix, err := NewPrivacy(PrivacyOptions{Mode: PrivacyAnonymizeClient, Clock: fc})
	if err != nil {
		t.Fatal(err)
	}
	ev := &Event{Client: addr, ClientName: "device:danas-laptop"}
	if !prefix.Apply(ev) || ev.ClientName != "" || ev.Client != netip.MustParseAddr("192.0.2.0") {
		t.Errorf("prefix mode logged %q, %v", ev.ClientName, ev.Client)
	}

	// The name excludes a device from the log (querylog.exclude.clients).
	excluded, err := NewPrivacy(PrivacyOptions{Mode: PrivacyFull, ExcludeClients: []string{"device:danas-laptop"}})
	if err != nil {
		t.Fatal(err)
	}
	if excluded.Apply(&Event{Client: addr, ClientName: "device:danas-laptop"}) || !excluded.Apply(&Event{Client: addr, ClientName: "device:sams-laptop"}) {
		t.Error("exclude.clients does not match the device by name")
	}
}
