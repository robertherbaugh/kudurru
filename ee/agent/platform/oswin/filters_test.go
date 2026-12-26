package oswin

import (
	"net/netip"
	"slices"
	"testing"
)

// flow is a connection that Windows asks the filters about.
type flow struct {
	layer         layer
	agent, system bool // the program file and the account
	local, remote string
}

// decide does what Windows does with the filters of one layer: the one with the highest
// weight that fits decides. "" means that none fits.
func decide(filters []filter, f flow) string {
	local, remote := netip.MustParseAddrPort(f.local), netip.MustParseAddrPort(f.remote)
	best := filter{}
	for _, x := range filters {
		fits := x.Layer == f.layer && (!x.Agent || f.agent && f.system) &&
			(!x.Remote.IsValid() || x.Remote.Contains(remote.Addr())) && (!x.Local.IsValid() || x.Local.Contains(local.Addr())) &&
			(x.LocalPort == 0 || x.LocalPort == local.Port()) && (x.RemotePorts == nil || slices.Contains(x.RemotePorts, remote.Port()))
		if fits && x.Weight > best.Weight {
			best = x
		}
	}
	switch {
	case best.Name == "":
		return ""
	case best.Permit && best.Hard:
		return "permit always"
	case best.Permit:
		return "permit"
	default:
		return "block"
	}
}

func TestFilters(t *testing.T) {
	const lan4, lan6 = "192.0.2.7:51000", "[2001:db8::7]:51000"
	strict := slices.Concat(reachStub, strictMode)
	for name, c := range map[string]struct {
		f              flow
		normal, strict string
	}{
		"a program asks the stub":              {flow{connect4, false, false, "127.0.0.1:51000", "127.0.0.55:53"}, "permit always", "permit always"},
		"the stub receives a query":            {flow{accept4, true, true, "127.0.0.55:53", "127.0.0.1:51000"}, "permit always", "permit always"},
		"a query of another machine to port53": {flow{accept4, false, false, "192.0.2.7:53", "198.51.100.1:51000"}, "", ""},
		"a program asks a foreign server":      {flow{connect4, false, false, lan4, "9.9.9.9:53"}, "", "block"},
		"with DNS over TLS":                    {flow{connect4, false, false, lan4, "9.9.9.9:853"}, "", "block"},
		"over IPv6":                            {flow{connect6, false, false, lan6, "[2620:fe::fe]:53"}, "", "block"},
		"over IPv6 with TLS":                   {flow{connect6, false, true, lan6, "[2620:fe::fe]:853"}, "", "block"},
		"the agent asks the network":           {flow{connect4, true, true, lan4, "192.0.2.1:53"}, "", "permit"},
		"the agent asks over IPv6":             {flow{connect6, true, true, lan6, "[2001:db8::1]:53"}, "", "permit"},
		"a user started the agent's file":      {flow{connect4, true, false, lan4, "9.9.9.9:53"}, "", "block"},
		"a service of Windows":                 {flow{connect4, false, true, lan4, "9.9.9.9:53"}, "", "block"},
		"a resolver on this computer":          {flow{connect4, false, false, "127.0.0.1:51000", "127.0.0.1:853"}, "", "permit"},
		"one on IPv6":                          {flow{connect6, false, false, "[::1]:51000", "[::1]:53"}, "", "permit"},
		"the web":                              {flow{connect4, false, false, lan4, "198.51.100.1:443"}, "", ""},
		"the web over IPv6":                    {flow{connect6, false, false, lan6, "[2001:db8::1]:443"}, "", ""},
	} {
		if got := decide(reachStub, c.f); got != c.normal {
			t.Errorf("%s: %q, want %q", name, got, c.normal)
		}
		if got := decide(strict, c.f); got != c.strict {
			t.Errorf("%s in strict mode: %q, want %q", name, got, c.strict)
		}
	}
	for _, f := range strict {
		if !f.Permit && !f.Hard {
			t.Errorf("%q can be overruled", f.Name)
		}
		if f.Agent && f.Hard {
			t.Errorf("%q overrules the firewall of the owner", f.Name)
		}
	}
}
