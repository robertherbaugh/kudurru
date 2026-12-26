package devices

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
)

func TestDiagnose(t *testing.T) {
	listener := api.DeviceListenerState{State: api.DeviceListenerListening, Address: "0.0.0.0:8443"}
	w := newWorld(t, func(o *Options) { o.Listener = func() api.DeviceListenerState { return listener } })
	got := func(want ...string) []api.DiagnosisMessage {
		t.Helper()
		all := w.service.Diagnose(t.Context())
		reasons := make([]string, len(all))
		for i, m := range all {
			reasons[i] = m.Reason
			if m.Hint == "" || m.Message == "" || m.Source == "" || !slices.Contains([]string{"info", "warning", "error"}, m.Severity) {
				t.Errorf("an incomplete message: %+v", m)
			}
		}
		if !slices.Equal(reasons, want) {
			t.Fatalf("%v, want %v", reasons, want)
		}
		return all
	}

	got() // no device could have tried the public endpoint
	d := w.fromFile("abcdefghij22", "annas-laptop")
	if m := got(ReasonPublicUnverified)[0]; !strings.Contains(m.Message, "the address dns.home.example:8443 works") || !strings.Contains(m.Hint, "hotspot") {
		t.Errorf("%+v", m)
	}
	w.status.Touch(d.Name, laptop, "doh", w.clock())
	got(ReasonPublicUnverified) // from the network of the server
	// Another node saw it: that proves the endpoint for the whole cluster.
	seen := w.clock()
	w.others = []NodeStatus{{Node: "dns2", Devices: []devicestatus.Entry{{ID: d.Name, LastSeen: seen, OutsideSeen: seen, Address: "192.0.2.7"}}}}
	got()
	w.others = []NodeStatus{{Node: "dns2", Err: errors.New("no answer")}}
	got(ReasonPublicUnverified)
	// Behind a proxy every device has a private address. Then its report is the proof, also
	// after it came home.
	report := deviceproto.Status{Protection: deviceproto.ProtectionProtected, Endpoint: "home"}
	w.status.Report(d.Name, report, w.clock())
	got(ReasonPublicUnverified)
	report.Endpoint = "away"
	w.status.Report(d.Name, report, w.clock())
	got()
	report.Endpoint = "home"
	w.status.Report(d.Name, report, w.clock())
	got()
	w.status.Forget(d.Name)
	got(ReasonPublicUnverified)
	w.status.Touch(d.Name, netip.MustParseAddr("8.8.4.4"), "doh", w.clock())
	got()

	w.seats = 0
	if m := got(ReasonNotLicensed)[0]; !strings.Contains(m.Message, "1 device is enrolled and the license covers none. It keeps working;") || !strings.Contains(m.Hint, "on the License page") {
		t.Errorf("%+v", m)
	}
	w.seats = 1
	got()
	w.fromFile("abcdefghij33", "bobs-laptop")
	if m := got(ReasonOverLimit)[0]; !strings.Contains(m.Message, "2 devices are enrolled and the license covers 1. They keep working;") || !strings.Contains(m.Hint, "on the License page") {
		t.Errorf("%+v", m)
	}
	w.seats = 100

	// Without a public endpoint a closed group has no DNS away from home.
	w.configure(func(c *config.Config) { c.Devices.Endpoints = c.Devices.Endpoints[:1] })
	got()
	w.group("strict", &v1alpha1.DeviceSettings{FailMode: v1alpha1.DeviceFailClosed})
	if m := got(ReasonClosedWithoutAway)[0]; m.Object != "ClientGroup/default/strict" || !strings.Contains(m.Message, "default/strict") {
		t.Errorf("%+v", m)
	}
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		w.group(name, &v1alpha1.DeviceSettings{FailMode: v1alpha1.DeviceFailClosed})
	}
	if m := got(ReasonClosedWithoutAway)[0]; m.Object != "" || !strings.Contains(m.Message, "default/a, default/b, default/c, default/d, default/e and 2 more") {
		t.Errorf("%+v", m)
	}

	listener = api.DeviceListenerState{State: api.DeviceListenerFailed, Address: "0.0.0.0:8443", Error: "address already in use"}
	if m := got(ReasonListenerFailed, ReasonClosedWithoutAway)[0]; m.Severity != "error" || !strings.Contains(m.Message, "address already in use") || !strings.Contains(m.Hint, "listeners.devices.address") {
		t.Errorf("%+v", m)
	}
	// Off: the seats still count, and nothing is said about the way in.
	listener.State = api.DeviceListenerOff
	w.configure(func(c *config.Config) { c.Devices.Enabled = false })
	got()
	w.seats = 1
	got(ReasonOverLimit)
}
