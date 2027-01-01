package blocking

import (
	"net/netip"
	"testing"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	engine "github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
	"github.com/robertherbaugh/kudurru/internal/stages/ingress"
)

// TestAddressFamilyParity runs each rule for an A question from an IPv4
// client and for the mirrored AAAA question from an IPv6 client. The verdict,
// list, rule and response shape must not depend on the address family.
func TestAddressFamilyParity(t *testing.T) {
	type side struct {
		client, addr, network, zero, custom, page string
		qtype                                     uint16
	}
	v4 := side{"10.0.0.5", "203.0.113.66", "10.0.0.0/24", "0.0.0.0", "192.0.2.1", "192.0.2.80", dns.TypeA}
	v6 := side{"fd00::5", "2001:db8::666", "fd00::/64", "::", "2001:db8::1", "2001:db8::80", dns.TypeAAAA}

	run := func(t *testing.T, s side, rule, allow, mode, matcher string) (int, string, pipeline.Status, uint16, bool) {
		t.Helper()
		lists := map[string][]string{"default/ads": {rule}}
		modes := map[string]engine.Mode{}
		spec := v1alpha1.PolicySpec{ClientGroupRefs: []string{"g"}, BlockListRefs: []string{"ads"}, BlockMode: v1alpha1.BlockResponse(mode)}
		objects := []*v1alpha1.BlockList{bl("ads", "block", urlSource)}
		if allow != "" {
			lists["default/allow"], modes["default/allow"] = []string{allow}, engine.ModeAllow
			spec.AllowListRefs = []string{"allow"}
			objects = append(objects, bl("allow", "allow", urlSource))
		}
		m := v1alpha1.ClientMatcher{CIDR: s.network}
		if matcher == "ip" {
			m = v1alpha1.ClientMatcher{IP: s.client}
		}
		ix := policy.Build(policy.Input{
			ClientGroups: []*v1alpha1.ClientGroup{cg("g", m)},
			Policies:     []*v1alpha1.Policy{{ObjectMeta: meta("p"), Spec: spec}},
			BlockLists:   objects,
			Lists:        compileLists(t, lists, modes),
		}, policy.Options{})
		st, err := New(Options{Index: policy.Static{Idx: ix},
			CustomV4: netip.MustParseAddr(v4.custom), CustomV6: netip.MustParseAddr(v6.custom),
			BlockPageV4: netip.MustParseAddr(v4.page), BlockPageV6: netip.MustParseAddr(v6.page)})
		if err != nil {
			t.Fatal(err)
		}
		typ := dns.TypeToString[s.qtype]
		up := &fakeUpstream{answers: map[string][]string{
			"www.example. " + typ: {"www.example. 300 IN " + typ + " " + s.addr},
		}}
		chain, err := pipeline.New(&ingress.Stage{NodeID: "test"}, identify.New(policy.Static{Idx: ix}, nil), st, up)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := chain.Serve(&pipeline.Request{Msg: query("www.example.", s.qtype, true),
			Client: pipeline.Client{Addr: netip.AddrPortFrom(netip.MustParseAddr(s.client), 40000), Proto: pipeline.ProtoUDP}})
		if err != nil {
			t.Fatal(err)
		}
		// Name the answered address by its role, so the families compare equal.
		answer := "none"
		if len(resp.Msg.Answer) == 1 {
			var got string
			switch rr := resp.Msg.Answer[0].(type) {
			case *dns.A:
				got = rr.A.String()
			case *dns.AAAA:
				got = rr.AAAA.String()
			}
			switch got {
			case s.zero:
				answer = "zero"
			case s.custom:
				answer = "custom"
			case s.page:
				answer = "page"
			case s.addr:
				answer = "upstream"
			default:
				answer = got
			}
		}
		code, _, ok := ede(resp.Msg)
		return resp.Msg.Rcode, answer, resp.Status, code, ok
	}

	for _, c := range []struct {
		name           string
		rule4, rule6   string
		allow4, allow6 string
		mode, matcher  string
		answer         string
	}{
		{name: "suffix rule", rule4: "||www.example^", rule6: "||www.example^", answer: "zero"},
		{name: "exact client address", rule4: "||www.example^", rule6: "||www.example^", matcher: "ip", answer: "zero"},
		{name: "regex rule", rule4: `/^www\./`, rule6: `/^www\./`, answer: "zero"},
		{name: "hosts line", rule4: "0.0.0.0 www.example", rule6: ":: www.example", answer: "zero"},
		{name: "loopback hosts line", rule4: "127.0.0.1 www.example", rule6: "::1 www.example", answer: "zero"},
		{name: "nxdomain", rule4: "||www.example^", rule6: "||www.example^", mode: "nxdomain", answer: "none"},
		{name: "refused", rule4: "||www.example^", rule6: "||www.example^", mode: "refused", answer: "none"},
		{name: "customIP", rule4: "||www.example^", rule6: "||www.example^", mode: "customIP", answer: "custom"},
		{name: "blockPage", rule4: "||www.example^", rule6: "||www.example^", mode: "blockPage", answer: "page"},
		{name: "answer address", rule4: "203.0.113.66", rule6: "2001:db8::666", answer: "zero"},
		{name: "answer address, adblock form", rule4: "||203.0.113.66^", rule6: "||2001:db8::666^", answer: "zero"},
		{name: "answer address, exact adblock form", rule4: "|203.0.113.66^", rule6: "|2001:db8::666^", answer: "zero"},
		{name: "answer address, long spelling", rule4: "203.0.113.66", rule6: "2001:0DB8:0:0::0666", answer: "zero"},
		{name: "answer address allowed", rule4: "203.0.113.66", rule6: "2001:db8::666", allow4: "203.0.113.66", allow6: "2001:db8::666", answer: "upstream"},
		{name: "dnstype", rule4: "||www.example^$dnstype=A", rule6: "||www.example^$dnstype=AAAA", answer: "zero"},
		{name: "client address", rule4: "||www.example^$client=10.0.0.5", rule6: "||www.example^$client=fd00::5", answer: "zero"},
		{name: "client network", rule4: "||www.example^$client=10.0.0.0/24", rule6: "||www.example^$client=fd00::/64", answer: "zero"},
		{name: "other client network", rule4: "||www.example^$client=10.9.0.0/24", rule6: "||www.example^$client=fd09::/64", answer: "upstream"},
		{name: "answer address with modifier", rule4: "203.0.113.66$client=10.0.0.5", rule6: "2001:db8::666$client=fd00::5", answer: "zero"},
		{name: "dnsrewrite", rule4: "||www.example^$dnsrewrite=192.0.2.1", rule6: "||www.example^$dnsrewrite=2001:db8::1", answer: "custom"},
		{name: "unsupported network rule", rule4: "203.0.113.0/24", rule6: "2001:db8::/32", answer: "upstream"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r4, a4, s4, e4, o4 := run(t, v4, c.rule4, c.allow4, c.mode, c.matcher)
			r6, a6, s6, e6, o6 := run(t, v6, c.rule6, c.allow6, c.mode, c.matcher)
			if r4 != r6 || a4 != a6 || s4 != s6 || e4 != e6 || o4 != o6 {
				t.Errorf("IPv4 = %d %s %s EDE %d/%v; IPv6 = %d %s %s EDE %d/%v", r4, a4, s4, e4, o4, r6, a6, s6, e6, o6)
			}
			if a4 != c.answer || a6 != c.answer {
				t.Errorf("answers %q (IPv4) and %q (IPv6), want %q", a4, a6, c.answer)
			}
		})
	}
}
