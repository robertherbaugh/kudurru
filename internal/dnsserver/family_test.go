package dnsserver

import (
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// TestWildcardListenerServesBothFamilies: the default listener address
// 0.0.0.0 also answers IPv6 clients, with one socket and with a group.
func TestWildcardListenerServesBothFamilies(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("this host has no IPv6:", err)
	}
	_ = ln.Close()
	for _, sockets := range []int{1, 4} {
		reg := runSocketRegistry(t, sockets, nil,
			Spec{Protocol: ProtoUDP, Address: "0.0.0.0:0"},
			Spec{Protocol: ProtoTCP, Address: "0.0.0.0:0"},
		)
		for _, p := range []Protocol{ProtoUDP, ProtoTCP} {
			_, port, err := net.SplitHostPort(reg.Addr(p).String())
			if err != nil {
				t.Fatal(err)
			}
			for _, host := range []string{"127.0.0.1", "::1"} {
				c := &dns.Client{Net: p.Network(), Timeout: 2 * time.Second}
				resp, _, err := c.Exchange(query("family.example."), net.JoinHostPort(host, port))
				if err != nil {
					t.Errorf("%d sockets, %s from %s: %v", sockets, p, host, err)
					continue
				}
				checkA(t, resp)
			}
		}
	}
}
