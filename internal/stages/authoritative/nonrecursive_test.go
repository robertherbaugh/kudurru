package authoritative

import (
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/zone"
)

// control.nonRecursiveQueries: refuse. A query with RD=0 gets local data or
// REFUSED; nothing after this stage sees it, the cache included.
func TestNonRecursiveQueries(t *testing.T) {
	now := time.Now()
	forward := build(t, dnsZone("forward.test.", func(z *v1alpha1.DNSZone) {
		z.Spec.Type = v1alpha1.ZoneTypeForward
		z.Spec.Forward = &v1alpha1.ForwardSpec{UpstreamGroup: "specific"}
	}))
	primary := build(t, dnsZone("local.test."), ep("www.local.test", "A", "192.0.2.1"), ep("out.local.test", "CNAME", "www.elsewhere.test"))
	snap, err := zone.NewSnapshot(1, true, forward, primary, stubStageZone(t, now, "127.0.0.1:53"))
	if err != nil {
		t.Fatal(err)
	}
	holder := new(zone.Holder)
	holder.Store(snap)
	for _, tc := range []struct {
		name          string
		q             string
		class         uint16
		lease         bool
		resolvedAlone bool // with RD=0 and the default, a later stage answers
		rcode         int  // with refuse
		answers       int
	}{
		{name: "no zone", q: "www.elsewhere.test.", resolvedAlone: true, rcode: dns.RcodeRefused},
		{name: "forward zone", q: "www.forward.test.", resolvedAlone: true, rcode: dns.RcodeRefused},
		{name: "other class", q: "authors.bind.", class: dns.ClassCHAOS, resolvedAlone: true, rcode: dns.RcodeRefused},
		{name: "local record", q: "www.local.test.", answers: 1},
		{name: "missing local record", q: "none.local.test.", rcode: dns.RcodeNameError},
		{name: "local alias that leaves", q: "out.local.test.", answers: 1},
		{name: "stub referral", q: "www.child.example.org."},
		{name: "lease", q: "laptop.elsewhere.test.", lease: true},
	} {
		for _, refuse := range []bool{false, true} {
			for _, rd := range []bool{false, true} {
				st := New(holder)
				st.Now = func() time.Time { return now }
				st.LocalRecords = &testLocalRecords{handled: tc.lease}
				m := new(dns.Msg)
				m.SetQuestion(tc.q, dns.TypeA)
				m.RecursionDesired = rd
				m.SetEdns0(1232, false)
				if tc.class != 0 {
					m.Question[0].Qclass = tc.class
				}
				next := new(recorder)
				r, err := st.Serve(&pipeline.Request{Msg: m, RefuseNonRecursive: refuse, Client: pipeline.Client{Addr: netip.MustParseAddrPort("192.0.2.5:12345"), Proto: pipeline.ProtoUDP}}, next.next)
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				if rd {
					// Not a matter of this setting: only that RD=1 still goes on.
					if tc.resolvedAlone && len(next.calls) != 1 {
						t.Errorf("%s, RD=1, refuse=%v: %d calls", tc.name, refuse, len(next.calls))
					}
					continue
				}
				if want := tc.resolvedAlone && !refuse; (len(next.calls) == 1) != want {
					t.Errorf("%s, refuse=%v: passed on %d times", tc.name, refuse, len(next.calls))
				}
				if !refuse && tc.resolvedAlone {
					continue
				}
				if r.Msg.Rcode != tc.rcode || len(r.Msg.Answer) < tc.answers {
					t.Errorf("%s, refuse=%v: %v", tc.name, refuse, r.Msg)
				}
				if tc.rcode == dns.RcodeRefused {
					ede, _ := r.Msg.IsEdns0().Option[0].(*dns.EDNS0_EDE)
					if r.Status != pipeline.StatusRefusedACL || ede == nil || ede.InfoCode != dns.ExtendedErrorCodeNotAuthoritative {
						t.Errorf("%s: refusal %+v", tc.name, r)
					}
				}
			}
		}
	}
}
