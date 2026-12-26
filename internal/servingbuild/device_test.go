package servingbuild

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/miekg/dns"
	extensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

const devicesOn = `{"enabled":true,"recordAddress":true,"endpoints":[{"id":"public","scope":"public","dns":"https://dns.example.net/dns-query"}]}`

func devicePin() string { return deviceproto.Pin([]byte("the key of this test")) }

// deviceIndexOf is the policy index of the present publication.
func deviceIndexOf(t *testing.T, f *fixture) *policy.Index {
	t.Helper()
	f.waitCurrent(t)
	lease, err := f.pub.CaptureHTTP(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	value, _ := lease.Bundle().Component("policy")
	ix, ok := value.(*policy.Index)
	if !ok {
		t.Fatal("no policy index in the publication")
	}
	return ix
}

func deviceObjectsOf(t *testing.T, f *fixture) DeviceObjects {
	t.Helper()
	f.waitCurrent(t)
	lease, err := f.pub.CaptureHTTP(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	value, _ := lease.Bundle().Component("runtime")
	owner, _ := value.(*RuntimeOwner)
	return owner.DeviceObjects()
}

func TestDevicesArePublishedWithTheImage(t *testing.T) {
	f := newFixture(t)
	f.builder.opts.DevicePins = func() []string { return []string{devicePin()} }
	device, wire := devicetest.New(t, "laptop-1", "default/staff", devicecred.FormHeader)
	presented := devicetest.Presented(t, wire)
	group := &public.ClientGroup{ObjectMeta: metav1.ObjectMeta{Name: "staff", Namespace: "default"}, Spec: public.ClientGroupSpec{Devices: &public.DeviceSettings{Strict: true}}}

	set := settings("192.0.2.11")
	set.Spec.Settings["devices"] = extensions.JSON{Raw: []byte(devicesOn)}
	apply := func(objects ...store.Object) {
		t.Helper()
		for _, object := range objects {
			if _, err := f.store.Apply(t.Context(), object, store.ApplyOptions{Manager: store.ManagerSystem}); err != nil {
				t.Fatal(err)
			}
		}
	}
	own := &public.Policy{ObjectMeta: metav1.ObjectMeta{Name: "staff", Namespace: "default"}, Spec: public.PolicySpec{ClientGroupRefs: []string{"staff"}, BlockListRefs: []string{"deny"}, Priority: 10}}
	apply(set, group, own, device)

	ix := deviceIndexOf(t, f)
	identity, denial := ix.VerifyDevice(presented, f.now)
	if denial != pipeline.DeviceAllowed || identity.Name != "laptop-1" || !identity.RecordAddress {
		t.Fatalf("%+v %v", identity, denial)
	}

	// The tag in a DNS answer has to be the one that the devices API computes from the
	// same settings, otherwise an agent fetches its config with every query.
	cfg, err := config.FromFlat(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Devices.Enabled, cfg.Devices.RecordAddress = true, true
	cfg.Devices.Endpoints = []config.DeviceEndpoint{{ID: "public", Scope: "public", DNS: "https://dns.example.net/dns-query"}}
	seed := deviceproto.Seed(deviceproto.SeedInput{Instance: f.store.Info().ClusterID, Endpoints: cfg.DeviceEndpoints(), Pins: []string{devicePin()}, Logging: cfg.DeviceLogging()})
	if want := devicev1.ConfigTag(seed, group.Spec.Devices, device); identity.ConfigTag != want {
		t.Fatalf("tag %s, want %s", identity.ConfigTag, want)
	}

	// The devices API reads the devices, groups and settings that these answers use.
	token := &devicev1.DeviceToken{ObjectMeta: metav1.ObjectMeta{Name: "abcdefghij22"}, Spec: devicev1.DeviceTokenSpec{
		SHA256: devicecred.Hash("a token"), Group: "default/staff", MaxUses: 1, CreatedBy: "User:admin"}}
	apply(token)
	objects := deviceObjectsOf(t, f)
	if objects.Config == nil || !objects.Config.Devices.Enabled || objects.ClusterID != f.store.Info().ClusterID || len(objects.Devices) != 1 || len(objects.Tokens) != 1 {
		t.Fatalf("%+v", objects)
	}
	if stored, ok := deviceIndexOf(t, f).StoredDevice(presented.ID); !ok || stored != objects.Devices[0] || stored.ResourceVersion == "" || objects.Tokens[0].Name != token.Name {
		t.Fatal("the devices API and the policy index do not read the same image")
	}
	if !slices.ContainsFunc(objects.Groups, func(g *public.ClientGroup) bool { return g.Name == "staff" && g.Spec.Devices.Strict }) {
		t.Fatal("no client group")
	}
	if objects := (*RuntimeOwner)(nil).DeviceObjects(); objects.Config != nil {
		t.Fatalf("%+v", objects)
	}

	// The published chain gives the device the policy of its group, and a query without
	// a credential from the same address the default one.
	m := new(dns.Msg)
	m.SetQuestion("blocked.example.", dns.TypeA)
	req := &pipeline.Request{Ctx: t.Context(), Msg: m, Client: pipeline.Client{Addr: netip.MustParseAddrPort("192.0.2.1:12345"), Proto: pipeline.ProtoDoH, Device: &pipeline.Device{Cred: presented}}}
	response, err := f.chain.Serve(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Close()
	wantIP(t, response, "192.0.2.11")
	if applied := policy.FromRequest(req).Policy; !req.Client.Device.Verified() || applied != "default/staff" {
		t.Fatalf("policy of the device: %q", applied)
	}
	plain := &pipeline.Request{Ctx: t.Context(), Msg: m.Copy(), Client: pipeline.Client{Addr: req.Client.Addr, Proto: pipeline.ProtoDoH}}
	if response, err = f.chain.Serve(plain); err != nil {
		t.Fatal(err)
	}
	defer response.Close()
	if applied := policy.FromRequest(plain).Policy; applied != "default/default" {
		t.Fatalf("policy without a credential: %q", applied)
	}

	// Disabling is one more commit; the next publication refuses the credential, and
	// the publication that was captured before it does not change.
	disabled := device.DeepCopy()
	disabled.Spec.State = devicev1.StateDisabled

	apply(disabled)
	next := deviceIndexOf(t, f)
	if _, denial := next.VerifyDevice(presented, f.now); denial != pipeline.DeviceDisabled {
		t.Fatalf("after disabling: %v", denial)
	}
	if _, denial := ix.VerifyDevice(presented, f.now); denial != pipeline.DeviceAllowed {
		t.Fatalf("the held publication changed: %v", denial)
	}

	// Off is not anonymous: the credential is refused as temporarily not usable.
	set = settings("192.0.2.11")
	set.Spec.Settings["devices"] = extensions.JSON{Raw: []byte(`{"enabled":false}`)}
	apply(set)
	next = deviceIndexOf(t, f)
	if _, denial := next.VerifyDevice(presented, f.now); denial != pipeline.DeviceUnavailable {
		t.Fatalf("with devices off: %v", denial)
	}
}

func TestDeviceSetSeed(t *testing.T) {
	cfg, err := config.FromFlat(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	pins := func() []string { return []string{devicePin()} }
	cluster := deviceSet(cfg, "store-id-of-this-cluster", pins, nil)
	if cluster.Enabled || cluster.RecordAddress != cfg.Devices.RecordAddress {
		t.Fatalf("%+v", cluster)
	}
	named := *cfg
	named.Devices.Instance = "store-id-of-this-cluster"
	if deviceSet(&named, "another-id", pins, nil).Seed != cluster.Seed {
		t.Error("devices.instance does not replace the cluster ID")
	}
	if deviceSet(cfg, "another-id", pins, nil).Seed == cluster.Seed || deviceSet(cfg, "store-id-of-this-cluster", nil, nil).Seed == cluster.Seed {
		t.Error("the instance or the pins do not go into the seed")
	}
}

func TestSharedCacheBypassWithDevices(t *testing.T) {
	cfg, err := config.FromFlat(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	cfg.RateLimit.Enabled = false
	lists, err := blocking.NewSnapshot(1)
	if err != nil {
		t.Fatal(err)
	}
	objects, err := zonecache.Prepare(zonecache.PrepareOptions{Lists: lists}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	device, _ := devicetest.New(t, "laptop-1", "default/default", devicecred.FormHeader)
	for name, tc := range map[string]struct {
		in     policy.DeviceSet
		reason string
	}{
		"off, none stored": {},
		"on, none stored":  {in: policy.DeviceSet{Enabled: true}},
		"one stored":       {in: policy.DeviceSet{Enabled: true, Devices: []*devicev1.Device{device}}, reason: "device-scope"},
	} {
		owners := &semanticOwners{config: cfg, objects: objects, policy: policy.Build(policy.Input{Devices: tc.in, Generation: 1}, policy.Options{})}
		if reason := sharedCacheBypass(owners); reason != tc.reason {
			t.Errorf("%s: %q, want %q", name, reason, tc.reason)
		}
	}
}
