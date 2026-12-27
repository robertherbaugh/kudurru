package control_test

import (
	"net/netip"
	"testing"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/nodehealth"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/stages/control"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
	"github.com/robertherbaugh/kudurru/internal/stages/ingress"
)

type forwarder struct{}

func (forwarder) Name() string { return "upstream" }

func (forwarder) Serve(req *pipeline.Request, _ pipeline.Next) (*pipeline.Response, error) {
	return pipeline.Reply(req, dns.RcodeSuccess, pipeline.StatusForwarded), nil
}

// The names that tell something about the node, in the stage order of serve: the
// client rules apply to the CHAOS names and not to the health names (#319).
func TestIdentityNames(t *testing.T) {
	stage := control.New(control.Options{Identity: &control.Identity{NodeID: "node-a", Hostname: "pod-7", Version: "1.2.3"}})
	chain := pipeline.MustNew(&ingress.Stage{NodeID: "node-a"}, identify.New(nil, nil), stage, forwarder{})
	ask := func(from, name string, class, qtype uint16) *dns.Msg {
		t.Helper()
		m := new(dns.Msg)
		m.SetQuestion(name, qtype)
		m.Question[0].Qclass = class
		m.SetEdns0(1232, false)
		r, err := chain.Serve(&pipeline.Request{Msg: m, Client: pipeline.Client{Addr: netip.AddrPortFrom(netip.MustParseAddr(from), 5300), Proto: pipeline.ProtoUDP}})
		if err != nil {
			t.Fatalf("%s from %s: %v", name, from, err)
		}
		return r.Msg
	}
	const inside, outside, loopback = "192.168.1.9", "10.66.0.9", "127.0.0.1"
	chaos := map[string]string{"version.bind.": "kudurru 1.2.3", "Version.Server.": "kudurru 1.2.3", "hostname.bind.": "pod-7", "id.server.": "pod-7"}
	health := map[string]string{nodehealth.Generic: "node-a 0", nodehealth.Target("node-a"): "node-a 0"}
	networks := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
	for _, tc := range []struct {
		name    string
		rules   control.Options
		answers map[string]bool // by client
	}{
		{"defaults", control.Options{}, map[string]bool{inside: true, outside: true, loopback: true}},
		{"allowed networks", control.Options{AllowedNetworks: networks}, map[string]bool{inside: true, outside: false, loopback: true}},
		{"blocked type", control.Options{BlockedQTypes: []uint16{dns.TypeTXT}}, map[string]bool{inside: false, loopback: false}},
		{"turned off", control.Options{RefuseIdentity: true}, map[string]bool{inside: false, outside: false, loopback: false}},
		{"turned off, allowed networks", control.Options{AllowedNetworks: networks, RefuseIdentity: true}, map[string]bool{inside: false, outside: false, loopback: false}},
		{"on again", control.Options{}, map[string]bool{outside: true}},
	} {
		// Each step replaces the rules of the running stage: no restart.
		view, err := control.NewView(tc.rules)
		if err != nil {
			t.Fatal(err)
		}
		if err := stage.Replace(view); err != nil {
			t.Fatal(err)
		}
		for from, answered := range tc.answers {
			for name, want := range chaos {
				m := ask(from, name, dns.ClassCHAOS, dns.TypeTXT)
				if !answered {
					ede, _ := m.IsEdns0().Option[0].(*dns.EDNS0_EDE)
					if m.Rcode != dns.RcodeRefused || len(m.Answer) != 0 || ede == nil || ede.InfoCode != dns.ExtendedErrorCodeProhibited {
						t.Errorf("%s: %s from %s was not refused: %v", tc.name, name, from, m)
					}
				} else if m.Rcode != dns.RcodeSuccess || !m.Authoritative || len(m.Answer) != 1 || m.Answer[0].(*dns.TXT).Txt[0] != want {
					t.Errorf("%s: %s from %s: %v", tc.name, name, from, m)
				}
			}
			for name, want := range health {
				if m := ask(from, name, dns.ClassINET, dns.TypeTXT); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 || m.Answer[0].(*dns.TXT).Txt[0] != want {
					t.Errorf("%s: %s from %s: %v", tc.name, name, from, m)
				}
			}
		}
		// Off refuses every type, so that no upstream is asked for such a name.
		if m := ask(loopback, "version.bind.", dns.ClassCHAOS, dns.TypeA); (m.Rcode == dns.RcodeRefused) != tc.rules.RefuseIdentity {
			t.Errorf("%s: another type of version.bind: %v", tc.name, m)
		}
	}
	if m := ask(loopback, "version.bind.", dns.ClassINET, dns.TypeTXT); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 0 {
		t.Errorf("class IN is an ordinary name: %v", m)
	}
}
