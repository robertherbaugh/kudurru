package policy

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
	"github.com/robertherbaugh/kudurru/internal/store/memory"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

var deviceNow = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)

// asDevice is a client that showed wire, checked against ix as the identify stage does.
func asDevice(t *testing.T, ix *Index, c pipeline.Client, wire string) pipeline.Client {
	t.Helper()
	d := &pipeline.Device{Cred: devicetest.Presented(t, wire), Checked: true}
	d.Identity, d.Denied = ix.VerifyDevice(d.Cred, deviceNow)
	c.Device = d
	return c
}

// A device behind an address, a MAC, a network, a name and a client ID that all
// belong to groups of other policies keeps its own group (dev-docs/device-agent.md
// 6.2).
func TestDeviceTierBeatsEveryOther(t *testing.T) {
	const mac = "02:00:00:00:00:01"
	laptop, wire := devicetest.New(t, "danas-laptop", "default/roaming", devicecred.FormHeader)
	groups := []*v1alpha1.ClientGroup{group(ns, "default", v1alpha1.ClientMatcher{CIDR: "0.0.0.0/0"}, v1alpha1.ClientMatcher{CIDR: "::/0"}), group(ns, "roaming")}
	policies := []*v1alpha1.Policy{pol(ns, "default", v1alpha1.PolicySpec{ClientGroupRefs: []string{"default"}}), pol(ns, "roaming", v1alpha1.PolicySpec{ClientGroupRefs: []string{"roaming"}})}
	for name, matcher := range map[string]v1alpha1.ClientMatcher{
		"ip": {IP: "192.0.2.10"}, "mac": {MAC: mac}, "cidr": {CIDR: "192.0.2.0/24"},
		"hostname": {Hostname: "tv.home"}, "glob": {NameGlob: "tv.*"}, "clientid": {ClientID: "tv"},
	} {
		groups = append(groups, group(ns, name, matcher))
		policies = append(policies, pol(ns, name, v1alpha1.PolicySpec{ClientGroupRefs: []string{name}, Priority: 100}))
	}
	at := deviceNow
	ix := Build(Input{ClientGroups: groups, Policies: policies, Devices: DeviceSet{Enabled: true, RecordAddress: true, Devices: []*devicev1.Device{laptop}}}, Options{Inventory: true})
	c := client("192.0.2.10")
	c.MACs, c.Names, c.ClientID, c.IdentityCaptured = []string{mac}, []string{"tv.home"}, "tv", true
	if m := ix.IdentifyAt(c, at); m.Tier != TierIP {
		t.Fatalf("anonymous: tier %v groups %v", m.Tier, m.GroupIDs)
	}
	dc := asDevice(t, ix, c, wire)
	m := ix.IdentifyAt(dc, at)
	if m.Tier != TierDevice || m.Tier.String() != "device" || !slices.Equal(m.GroupIDs, []string{"default/roaming"}) {
		t.Fatalf("device: tier %v groups %v", m.Tier, m.GroupIDs)
	}
	if d := ix.Select(m, at); d.Policy != "default/roaming" {
		t.Fatalf("policy %q", d.Policy)
	}
	id := dc.Device.Identity
	if id.ID != laptop.Name || id.Name != "danas-laptop" || id.Group != "default/roaming" || id.CredentialID != laptop.Spec.Credentials[0].ID ||
		id.LogName != "device:danas-laptop" || !slices.Equal(id.ClientNames, []string{"danas-laptop.devices.internal"}) || !id.RecordAddress || id.PrivateZones {
		t.Fatalf("identity %+v", id)
	}
	if want := devicev1.ConfigTag([32]byte{}, nil, laptop); id.ConfigTag != want {
		t.Fatalf("tag %q, want %q", id.ConfigTag, want)
	}

	// A credential that is not verified is never matched by its address either.
	other, _ := devicecred.Generate(devicecred.FormHeader)
	bad := asDevice(t, ix, c, other)
	if m := ix.IdentifyAt(bad, at); m.Tier != TierDefault {
		t.Fatalf("refused credential: tier %v groups %v", m.Tier, m.GroupIDs)
	}
	// Nor is an identity that this index does not have.
	gone := c
	gone.Device = &pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}
	if m := ix.IdentifyAt(gone, at); m.Tier != TierDefault {
		t.Fatalf("a device of another index: tier %v", m.Tier)
	}
	if ix.ClientIndependent() || !ix.HasDevices() {
		t.Fatal("answers do not depend on the client although a device exists")
	}
}

func TestVerifyDevice(t *testing.T) {
	agent, agentWire := devicetest.New(t, "agent", "default/default", devicecred.FormHeader)
	profile, profileWire := devicetest.New(t, "profile", "default/default", devicecred.FormPath)
	disabled, disabledWire := devicetest.New(t, "disabled", "default/default", devicecred.FormHeader)
	disabled.Spec.State = devicev1.StateDisabled
	pending, pendingWire := devicetest.New(t, "pending", "default/default", devicecred.FormHeader)
	pending.Spec.State = devicev1.StatePending
	// A rotation: the old credential ends at expires, the new one has no end.
	expires := metav1.NewTime(deviceNow.Add(time.Hour))
	newWire, newID := devicecred.Generate(devicecred.FormHeader)
	agent.Spec.Credentials[0].ExpiresAt = &expires
	agent.Spec.Credentials = append(agent.Spec.Credentials, devicev1.DeviceCredential{ID: newID, Form: "header", SHA256: devicecred.Hash(newWire), CreatedAt: metav1.NewTime(deviceNow)})
	set := DeviceSet{Enabled: true, Devices: []*devicev1.Device{agent, profile, disabled, pending}}
	ix := Build(Input{ClientGroups: []*v1alpha1.ClientGroup{group(ns, "default")}, Devices: set}, Options{})

	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	secretOf := func(wire, of string) string { return wire[:devicecred.HeaderLen-43] + of[devicecred.HeaderLen-43:] }
	otherForm := devicetest.Presented(t, agentWire)
	otherForm.Form = devicecred.FormPath
	for _, tc := range []struct {
		name   string
		p      devicecred.Presented
		at     time.Time
		device string
		denied pipeline.DeviceDenial
	}{
		{"agent", devicetest.Presented(t, newWire), deviceNow, "agent", pipeline.DeviceAllowed},
		{"before the end of the overlap", devicetest.Presented(t, agentWire), expires.Add(-time.Nanosecond), "agent", pipeline.DeviceAllowed},
		{"at the end of the overlap", devicetest.Presented(t, agentWire), expires.Time, "", pipeline.DeviceExpired},
		{"new one after the overlap", devicetest.Presented(t, newWire), expires.Add(time.Hour), "agent", pipeline.DeviceAllowed},
		{"profile", devicetest.Presented(t, profileWire), deviceNow, "profile", pipeline.DeviceAllowed},
		{"profile in upper case", devicetest.Presented(t, strings.ToUpper(profileWire)), deviceNow, "profile", pipeline.DeviceAllowed},
		{"disabled", devicetest.Presented(t, disabledWire), deviceNow, "", pipeline.DeviceDisabled},
		{"pending", devicetest.Presented(t, pendingWire), deviceNow, "", pipeline.DevicePending},
		{"unknown ID", devicetest.Presented(t, unknown), deviceNow, "", pipeline.DeviceUnknown},
		{"wrong secret", devicetest.Presented(t, secretOf(newWire, unknown)), deviceNow, "", pipeline.DeviceUnknown},
		{"wrong secret of a disabled device", devicetest.Presented(t, secretOf(disabledWire, unknown)), deviceNow, "", pipeline.DeviceUnknown},
		{"wrong secret after the overlap", devicetest.Presented(t, secretOf(agentWire, unknown)), expires.Time, "", pipeline.DeviceUnknown},
		{"wrong form", otherForm, deviceNow, "", pipeline.DeviceUnknown},
		{"nothing", devicecred.Presented{}, deviceNow, "", pipeline.DeviceUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, denied := ix.VerifyDevice(tc.p, tc.at)
			if denied != tc.denied || (id != nil) != (tc.device != "") || id != nil && (id.Name != tc.device || id.CredentialID != tc.p.ID) {
				t.Fatalf("identity %+v, denial %v", id, denied)
			}
			if n := testing.AllocsPerRun(100, func() { _, _ = ix.VerifyDevice(tc.p, tc.at) }); n != 0 {
				t.Fatalf("%v allocations", n)
			}
		})
	}

	// An administrator asks as the device: only as one that may query.
	for _, d := range []*devicev1.Device{agent, profile, disabled, pending} {
		id, ok := ix.DeviceByID(d.Name)
		if ok != (d.Spec.State == devicev1.StateActive) || ok && (id.Name != d.Spec.Name || id.CredentialID != "") {
			t.Errorf("DeviceByID(%s) = %+v, %v", d.Spec.Name, id, ok)
		}
		for _, c := range d.Spec.Credentials {
			if got, ok := ix.StoredDevice(c.ID); !ok || got != d {
				t.Errorf("StoredDevice of %s: %v", d.Spec.Name, ok)
			}
		}
	}
	if _, ok := ix.DeviceByID("abcdefghij23"); ok {
		t.Error("an unknown device may query")
	}
	if n := ix.CountedDevices(); n != 3 {
		t.Errorf("%d devices counted, want 3: a pending one uses no seat", n)
	}

	// Turned off, not loaded, and turned on without a device.
	set.Enabled = false
	off := Build(Input{Devices: set}, Options{})
	for name, ix := range map[string]*Index{"off": off, "no index": nil, "never configured": Build(Input{}, Options{})} {
		if id, denied := ix.VerifyDevice(devicetest.Presented(t, newWire), deviceNow); id != nil || denied != pipeline.DeviceUnavailable {
			t.Errorf("%s: %+v, %v", name, id, denied)
		}
		if _, ok := ix.DeviceByID(agent.Name); ok {
			t.Errorf("%s: DeviceByID found the device", name)
		}
	}
	if _, ok := off.StoredDevice(newID); !ok || off.CountedDevices() != 3 || !off.HasDevices() {
		t.Error("devices that are turned off are not stored any more")
	}
	if (*Index)(nil).CountedDevices() != 0 || (*Index)(nil).HasDevices() {
		t.Error("a nil index has devices")
	}
	if _, denied := Build(Input{Devices: DeviceSet{Enabled: true}}, Options{}).VerifyDevice(devicetest.Presented(t, newWire), deviceNow); denied != pipeline.DeviceUnknown {
		t.Errorf("enabled without a device: %v", denied)
	}
}

func diagnosesOf(ix *Index, reason string) (out []Diagnosis) {
	for _, d := range ix.Diagnoses() {
		if d.Reason == reason {
			out = append(out, d)
		}
	}
	return out
}

// A missing or disabled group leaves the device filtered by the default group.
func TestDeviceWithoutItsGroup(t *testing.T) {
	def := group(ns, "default")
	def.Spec.Devices = &v1alpha1.DeviceSettings{Notice: "default notice", PrivateZones: v1alpha1.DevicePrivateZonesAllow}
	off := group(ns, "off")
	off.Annotations = map[string]string{v1alpha1.EnabledAnnotation: "false"}
	for reason, name := range map[string]string{ReasonMissingReference: "default/gone", ReasonDisabled: "default/off"} {
		d, wire := devicetest.New(t, "laptop", name, devicecred.FormHeader)
		in := Input{ClientGroups: []*v1alpha1.ClientGroup{def, off}, Policies: []*v1alpha1.Policy{pol(ns, "default", v1alpha1.PolicySpec{ClientGroupRefs: []string{"default"}})}, Devices: DeviceSet{Enabled: true, Devices: []*devicev1.Device{d}}}
		ix := Build(in, Options{})
		c := asDevice(t, ix, client("192.0.2.1"), wire)
		m := ix.IdentifyAt(c, deviceNow)
		if m.Tier != TierDevice || !slices.Equal(m.GroupIDs, []string{"default/default"}) || ix.Select(m, deviceNow).Policy != "default/default" {
			t.Errorf("%s: tier %v groups %v", name, m.Tier, m.GroupIDs)
		}
		id := c.Device.Identity
		if id.Group != "default/default" || !id.PrivateZones || id.ConfigTag != devicev1.ConfigTag([32]byte{}, def.Spec.Devices, d) {
			t.Errorf("%s: identity %+v", name, id)
		}
		if got := diagnosesOf(ix, reason); len(got) != 1 || got[0].Kind != "Device" || got[0].Object != d.Name || !strings.Contains(got[0].Message, name) {
			t.Errorf("%s: diagnoses %v", name, got)
		}

		// Without a default group either there is no group, and the fallback policy.
		in.ClientGroups = nil
		ix = Build(in, Options{})
		c = asDevice(t, ix, client("192.0.2.1"), wire)
		if m := ix.IdentifyAt(c, deviceNow); m.Tier != TierDevice || len(m.GroupIDs) != 0 || ix.Select(m, deviceNow).Policy != "default/default" || c.Device.Identity.Group != "" {
			t.Errorf("%s without any group: tier %v groups %v", name, m.Tier, m.GroupIDs)
		}
	}
}

func TestDeviceDuplicateCredential(t *testing.T) {
	first, wire := devicetest.New(t, "first", "default/default", devicecred.FormHeader)
	second, _ := devicetest.New(t, "second", "default/default", devicecred.FormHeader)
	second.Spec.EnrolledAt = metav1.NewTime(devicetest.Enrolled.Add(time.Second))
	second.Spec.Credentials = slices.Clone(first.Spec.Credentials)
	for _, order := range [][]*devicev1.Device{{first, second}, {second, first}} {
		ix := Build(Input{ClientGroups: []*v1alpha1.ClientGroup{group(ns, "default")}, Devices: DeviceSet{Enabled: true, Devices: order}}, Options{})
		if id, denied := ix.VerifyDevice(devicetest.Presented(t, wire), deviceNow); id == nil || id.Name != "first" {
			t.Fatalf("identity %+v, denial %v", id, denied)
		}
		if got := diagnosesOf(ix, ReasonDuplicateCredential); len(got) != 1 || got[0].Object != second.Name || strings.Contains(got[0].String(), wire) {
			t.Fatalf("diagnoses %v", got)
		}
		if _, ok := ix.DeviceByID(second.Name); ok {
			t.Fatal("a device without a credential of its own may query")
		}
	}
}

// One bad record never hides the others, and thousands of equal problems do not
// flood the message list.
func TestDeviceDiagnosesAreBounded(t *testing.T) {
	good, wire := devicetest.New(t, "good", "default/default", devicecred.FormHeader)
	bad, badWire := devicetest.New(t, "bad", "default/default", devicecred.FormHeader)
	bad.Spec.Platform = "toaster"
	again := good.DeepCopy()
	again.Spec.EnrolledAt = metav1.NewTime(devicetest.Enrolled.Add(time.Hour))
	again.Spec.Name = "again"
	devices := []*devicev1.Device{nil, bad, again, good}
	for i := range maxDeviceDiagnoses + 25 {
		d, _ := devicetest.New(t, fmt.Sprintf("d%d", i), "default/gone", devicecred.FormHeader)
		devices = append(devices, d)
	}
	ix := Build(Input{ClientGroups: []*v1alpha1.ClientGroup{group(ns, "default")}, Devices: DeviceSet{Enabled: true, Devices: devices}}, Options{})
	if id, _ := ix.VerifyDevice(devicetest.Presented(t, wire), deviceNow); id == nil || id.Name != "good" {
		t.Fatalf("the valid device: %+v", id)
	}
	if _, denied := ix.VerifyDevice(devicetest.Presented(t, badWire), deviceNow); denied != pipeline.DeviceUnknown {
		t.Fatalf("the invalid device: %v", denied)
	}
	if got := diagnosesOf(ix, ReasonInvalidDevice); len(got) != 2 {
		t.Fatalf("diagnoses %v", got)
	}
	got := diagnosesOf(ix, ReasonMissingReference)
	if len(got) != maxDeviceDiagnoses+1 || got[0].Object != "" || !strings.HasPrefix(got[0].Message, "25 more devices") {
		t.Fatalf("%d diagnoses, first %v", len(got), got[0])
	}
}

// The builder rebuilds the index when the DeviceSet of the zone cache changes.
func TestBuilderTakesDevicesInput(t *testing.T) {
	const input = "devices"
	st := memory.New()
	defer func() { _ = st.Close() }()
	zc, err := zonecache.New(st, zonecache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := zc.Register(Builder(Options{DevicesInput: input}, nil)); err != nil {
		t.Fatal(err)
	}
	go func() { _ = zc.Start(t.Context()) }()
	src := Source{Cache: zc}
	waitFor(t, "the first index", func() bool { return src.Index() != nil })
	d, wire := devicetest.New(t, "laptop", "default/default", devicecred.FormHeader)
	p := devicetest.Presented(t, wire)
	if _, denied := src.Index().VerifyDevice(p, deviceNow); denied != pipeline.DeviceUnavailable {
		t.Fatalf("without a set: %v", denied)
	}
	zc.SetInput(input, DeviceSet{Enabled: true, Devices: []*devicev1.Device{d}})
	waitFor(t, "the device", func() bool { id, _ := src.Index().VerifyDevice(p, deviceNow); return id != nil })
	zc.SetInput(input, DeviceSet{Enabled: true})
	waitFor(t, "the revocation", func() bool {
		_, denied := src.Index().VerifyDevice(p, deviceNow)
		return denied == pipeline.DeviceUnknown
	})
}

// BenchmarkDevice is the cost of a query with a credential: verification and
// identification against 10,000 devices.
func BenchmarkDevice(b *testing.B) {
	in, wire := manyDevices(b, 10000)
	ix := Build(in, Options{})
	c := pipeline.Client{Addr: netip.MustParseAddrPort("192.0.2.1:5353"), Device: &pipeline.Device{Checked: true}}
	b.ReportAllocs()
	for b.Loop() {
		c.Device.Identity, c.Device.Denied = ix.VerifyDevice(devicetest.Presented(b, wire), deviceNow)
		if ix.IdentifyAt(c, deviceNow).Tier != TierDevice {
			b.Fatal("not identified")
		}
	}
}

// BenchmarkBuildDevices is what every change of a policy costs with 10,000 devices.
func BenchmarkBuildDevices(b *testing.B) {
	in, _ := manyDevices(b, 10000)
	b.ReportAllocs()
	for b.Loop() {
		_ = Build(in, Options{})
	}
}

func manyDevices(b *testing.B, n int) (Input, string) {
	in := Input{Devices: DeviceSet{Enabled: true}}
	for g := range 20 {
		cg := group(ns, fmt.Sprintf("g%d", g))
		cg.Spec.Devices = &v1alpha1.DeviceSettings{InternalDomains: []string{"corp.example", "home.arpa"}, Notice: "notice"}
		in.ClientGroups = append(in.ClientGroups, cg)
	}
	var wire string
	for i := range n {
		var d *devicev1.Device
		d, wire = devicetest.New(b, fmt.Sprintf("d%d", i), fmt.Sprintf("default/g%d", i%20), devicecred.FormHeader)
		in.Devices.Devices = append(in.Devices.Devices, d)
	}
	return in, wire
}
