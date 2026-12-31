package identify

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
)

// forbiddenNames fails the test when a source of names or MACs is asked about the
// address of a device.
type forbiddenNames struct{ t *testing.T }

func (f forbiddenNames) Hostnames(netip.Addr) []string {
	f.t.Error("a hostname source was asked about the address of a device")
	return []string{"tv.home"}
}

func (f forbiddenNames) LeaseMAC(netip.Addr, time.Time) (string, bool) {
	f.t.Error("the DHCP leases were asked about the address of a device")
	return "02:00:00:00:00:01", true
}

func deviceIndex(devices ...*devicev1.Device) *policy.Index {
	g := func(name string, clients ...v1alpha1.ClientMatcher) *v1alpha1.ClientGroup {
		return &v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: v1alpha1.ClientGroupSpec{Clients: clients}}
	}
	roaming := g("roaming")
	roaming.Spec.RateLimitExempt = true
	return policy.Build(policy.Input{
		ClientGroups: []*v1alpha1.ClientGroup{
			g("default", v1alpha1.ClientMatcher{CIDR: "0.0.0.0/0"}), roaming,
			g("tv", v1alpha1.ClientMatcher{IP: "192.0.2.9"}, v1alpha1.ClientMatcher{MAC: "02:00:00:00:00:01"}, v1alpha1.ClientMatcher{Hostname: "tv.home"}, v1alpha1.ClientMatcher{ClientID: "tv"}),
		},
		Policies: []*v1alpha1.Policy{
			{ObjectMeta: metav1.ObjectMeta{Name: "roaming", Namespace: "default"}, Spec: v1alpha1.PolicySpec{ClientGroupRefs: []string{"roaming"}}},
		},
		Devices: policy.DeviceSet{Enabled: true, Devices: devices},
	}, policy.Options{Inventory: true})
}

func deviceRequest(t *testing.T, wire string) *pipeline.Request {
	return &pipeline.Request{Received: time.Now(), Client: pipeline.Client{
		Addr: netip.MustParseAddrPort("192.0.2.9:4711"), ClientID: "tv", Names: []string{"tv.home"}, MACs: []string{"02:00:00:00:00:01"},
		Tags: []string{"child"}, InventorySource: "source", GroupIDs: []string{"default/tv"},
		Device: &pipeline.Device{Cred: devicetest.Presented(t, wire)},
	}}
}

func pass(*pipeline.Request) (*pipeline.Response, error) { return nil, nil }

// A device is its one group and its one name; nothing that belongs to its address is
// asked or kept (dev-docs/device-agent.md 6.2).
func TestDeviceIdentity(t *testing.T) {
	d, wire := devicetest.New(t, "danas-laptop", "default/roaming", devicecred.FormHeader)
	st := New(policy.Static{Idx: deviceIndex(d)}, nil)
	st.Inventory, st.Hostnames, st.FallbackHostnames, st.LeaseMACs = forbiddenInventory{}, forbiddenNames{t}, forbiddenNames{t}, forbiddenNames{t}
	r := deviceRequest(t, wire)
	if ok, err := st.DeviceVerified(r); !ok || err != nil {
		t.Fatalf("early check: %v, %v", ok, err)
	}
	if ok, err := st.RateLimitExempt(r); !ok || err != nil {
		t.Fatalf("exemption of the group: %v, %v", ok, err)
	}
	if _, err := st.Serve(r, pass); err != nil {
		t.Fatal(err)
	}
	c := r.Client
	if !c.Device.Verified() || !slices.Equal(c.GroupIDs, []string{"default/roaming"}) || !slices.Equal(c.Names, []string{"danas-laptop.devices.internal"}) ||
		c.ClientID != "" || c.MACs != nil || c.Tags != nil || c.InventorySource != "" || !c.IdentityCaptured {
		t.Fatalf("client %+v", c)
	}
	if p := policy.FromRequest(r); p == nil || p.Policy != "default/roaming" {
		t.Fatalf("policy %+v", p)
	}
}

// One query uses one index: a revocation between the early check and the identify
// position changes nothing, and one before the query refuses it.
func TestDeviceKeepsItsIndex(t *testing.T) {
	d, wire := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	src := &switchIndex{ix: deviceIndex(d)}
	st := New(src, nil)
	r := deviceRequest(t, wire)
	if ok, _ := st.DeviceVerified(r); !ok {
		t.Fatal("not verified")
	}
	src.ix = deviceIndex()
	if _, err := st.Serve(r, pass); err != nil || !r.Client.Device.Verified() || r.Policy == nil {
		t.Fatalf("the query changed its index: %+v, %v", r.Client.Device, err)
	}
	r = deviceRequest(t, wire)
	if ok, _ := st.DeviceVerified(r); ok || r.Client.Device.Denied != pipeline.DeviceUnknown {
		t.Fatalf("after the revocation: %+v", r.Client.Device)
	}
	// The other direction: refused early stays refused.
	src.ix = deviceIndex(d)
	if _, err := st.Serve(r, pass); err != nil || r.Client.Device.Verified() || r.Policy != nil || r.Client.GroupIDs != nil {
		t.Fatalf("a refused query was accepted later: %+v, %v", r.Client, err)
	}
	if ok, _ := st.RateLimitExempt(r); ok {
		t.Fatal("a refused credential has an exemption")
	}
}

// The log observer asks Decide about a query that the ingress stage answered itself:
// for a device it is the policy of its own group, never the one of its address, and a
// refused credential has none.
func TestDecideForDevice(t *testing.T) {
	d, wire := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	src := &switchIndex{ix: deviceIndex(d)}
	st := New(src, nil)
	r := deviceRequest(t, wire)
	if ok, _ := st.DeviceVerified(r); !ok {
		t.Fatal("not verified")
	}
	src.ix = deviceIndex()
	if got := st.Decide(r); got == nil || got.Policy != "default/roaming" || r.Policy != nil {
		t.Fatalf("decision %+v, request policy %v", got, r.Policy)
	}
	for _, early := range []bool{true, false} {
		r = deviceRequest(t, wire)
		if early {
			if ok, _ := st.DeviceVerified(r); ok {
				t.Fatal("a revoked device is verified")
			}
		}
		if got := st.Decide(r); got != nil || r.Client.GroupIDs != nil {
			t.Fatalf("checked early %v: a refused credential has the decision %+v", early, got)
		}
	}
}

type switchIndex struct{ ix *policy.Index }

func (s *switchIndex) Index() *policy.Index { return s.ix }

func TestDeviceDenials(t *testing.T) {
	d, wire := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	d.Spec.State = devicev1.StateDisabled
	other, _ := devicecred.Generate(devicecred.FormHeader)
	for name, tc := range map[string]struct {
		src  Source
		wire string
		want pipeline.DeviceDenial
	}{
		"unknown":  {policy.Static{Idx: deviceIndex(d)}, other, pipeline.DeviceUnknown},
		"disabled": {policy.Static{Idx: deviceIndex(d)}, wire, pipeline.DeviceDisabled},
		"no index": {policy.Static{}, wire, pipeline.DeviceUnavailable},
		"off":      {policy.Static{Idx: index()}, wire, pipeline.DeviceUnavailable},
	} {
		r := deviceRequest(t, tc.wire)
		if _, err := New(tc.src, nil).Serve(r, pass); err != nil {
			t.Fatal(err)
		}
		if got := r.Client.Device; got.Verified() || !got.Checked || got.Denied != tc.want || r.Client.GroupIDs != nil || r.Client.Names != nil || r.Policy != nil {
			t.Errorf("%s: device %+v client %+v", name, got, r.Client)
		}
	}
	// A credential that came with a serving cut never falls back to another index.
	r := deviceRequest(t, wire)
	r.Serving = identityLease{}
	if ok, err := New(forbiddenIndex{}, nil).DeviceVerified(r); ok || err == nil {
		t.Fatalf("%v, %v", ok, err)
	}
	if ok, err := New(forbiddenIndex{}, nil).DeviceVerified(&pipeline.Request{}); ok || err != nil {
		t.Fatalf("a query without a credential: %v, %v", ok, err)
	}
}

// A Device that is already filled is resolved again, without changing the object that
// other requests share.
func TestDeviceCheckedBefore(t *testing.T) {
	d, wire := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	ix := deviceIndex(d)
	identity, ok := ix.DeviceByID(d.Name)
	if !ok {
		t.Fatal("no identity")
	}
	now := time.Now()
	for name, shared := range map[string]pipeline.Device{
		"an administrator asks as the device":   {Checked: true, Charged: true, Identity: identity},
		"a request that lost its context":       {Cred: devicetest.Presented(t, wire), Checked: true, Charged: true, Identity: identity},
		"refused before, enrolled in the index": {Cred: devicetest.Presented(t, wire), Checked: true, Charged: true, Denied: pipeline.DeviceUnknown},
	} {
		before := shared
		r := &pipeline.Request{Ctx: context.Background(), Received: now, Client: pipeline.Client{Addr: netip.MustParseAddrPort("192.0.2.9:1"), Device: &shared}}
		if ok, err := New(policy.Static{Idx: ix}, nil).DeviceVerified(r); !ok || err != nil || !r.Client.Device.Charged || !slices.Equal(r.Client.GroupIDs, []string{"default/roaming"}) {
			t.Errorf("%s: %v, %v, %+v", name, ok, err, r.Client)
		}
		if shared != before || r.Client.Device == &shared {
			t.Errorf("%s: the shared Device was changed", name)
		}
		r = &pipeline.Request{Received: now, Client: pipeline.Client{Addr: netip.MustParseAddrPort("192.0.2.9:1"), Device: &shared}}
		if ok, _ := New(policy.Static{Idx: deviceIndex()}, nil).DeviceVerified(r); ok || r.Client.Device.Denied != pipeline.DeviceUnknown {
			t.Errorf("%s: an identity survived the revocation: %+v", name, r.Client.Device)
		}
	}
	// An identity made up without any index is not one.
	r := &pipeline.Request{Received: now, Client: pipeline.Client{Device: &pipeline.Device{Checked: true}}}
	if ok, _ := New(policy.Static{Idx: ix}, nil).DeviceVerified(r); ok {
		t.Error("nothing was verified")
	}
}
