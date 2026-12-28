package platform

import (
	"net/netip"
	"testing"
)

func TestCLAT(t *testing.T) {
	for a, want := range map[string]bool{
		"192.0.0.1": true, "192.0.0.7": true, "::ffff:192.0.0.1": true,
		"192.0.0.8": false, "192.168.1.1": false, "fe80::1": false,
	} {
		if got := CLAT(netip.MustParseAddr(a)); got != want {
			t.Errorf("CLAT(%s) = %v", a, got)
		}
	}
	if CLAT(netip.Addr{}) {
		t.Error("no address is a translator")
	}
}
