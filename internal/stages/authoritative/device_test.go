package authoritative

import (
	"testing"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/zone"
)

// A verified device whose group allows it passes the allowOnlyPrivate rule from
// anywhere, also at the end of an alias. Lists and deny stay as they are
// (dev-docs/device-agent.md 6.4).
func TestPrivateZonesOfDevices(t *testing.T) {
	access := func(mode v1alpha1.AccessMode) func(*v1alpha1.DNSZone) {
		return func(dz *v1alpha1.DNSZone) {
			dz.Spec.Policy.QueryAccess, dz.Spec.Policy.QueryACL = mode, []string{"10.0.0.0/8"}
		}
	}
	snap, err := zone.NewSnapshot(1, true,
		build(t, dnsZone("private.example.", access(v1alpha1.AccessAllowOnlyPrivate)), ep("host.private.example", "A", "10.0.0.1")),
		build(t, dnsZone("denied.example.", access(v1alpha1.AccessDeny)), ep("host.denied.example", "A", "10.0.0.2")),
		build(t, dnsZone("listed.example.", access(v1alpha1.AccessUseNetworkACL)), ep("host.listed.example", "A", "10.0.0.3")),
		build(t, dnsZone("open.example."), ep("alias.open.example", "CNAME", "host.private.example")),
	)
	if err != nil {
		t.Fatal(err)
	}
	h := new(zone.Holder)
	h.Store(snap)
	st := New(h)
	verified := func(allow bool) *pipeline.Device {
		return &pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23", PrivateZones: allow}}
	}
	for name, tc := range map[string]struct {
		device *pipeline.Device
		client string
		want   map[string]int // number of answer records; -1 refused
	}{
		"anonymous from outside": {nil, "203.0.113.5", map[string]int{"host.private.example.": -1, "host.denied.example.": -1, "host.listed.example.": -1, "alias.open.example.": 1}},
		"follow, from outside":   {verified(false), "203.0.113.5", map[string]int{"host.private.example.": -1, "host.denied.example.": -1, "host.listed.example.": -1, "alias.open.example.": 1}},
		"follow, from the LAN":   {verified(false), "10.0.0.9", map[string]int{"host.private.example.": 1, "host.denied.example.": -1, "host.listed.example.": 1, "alias.open.example.": 2}},
		"allow, from outside":    {verified(true), "203.0.113.5", map[string]int{"host.private.example.": 1, "host.denied.example.": -1, "host.listed.example.": -1, "alias.open.example.": 2}},
		"allow, not verified":    {&pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown}, "203.0.113.5", map[string]int{"host.private.example.": -1}},
	} {
		for qname, want := range tc.want {
			req := (&Case{Qname: qname, Qtype: dns.TypeA, Client: tc.client}).request()
			req.Client.Device = tc.device
			resp, err := st.Serve(req, func(*pipeline.Request) (*pipeline.Response, error) {
				t.Errorf("%s: %s left the zone", name, qname)
				return nil, pipeline.ErrNoAnswer
			})
			if err != nil {
				t.Fatal(err)
			}
			got := len(resp.Msg.Answer)
			if resp.Msg.Rcode == dns.RcodeRefused {
				got = -1
			}
			if got != want {
				t.Errorf("%s: %s has %d answers, want %d", name, qname, got, want)
			}
		}
	}
}
