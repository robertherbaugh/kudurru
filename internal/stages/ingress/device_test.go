package ingress

import (
	"errors"
	"testing"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/nodehealth"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

func builtin(name string, qtype, class uint16, d *pipeline.Device) *pipeline.Request {
	r := udpReq("192.0.2.1:1", name)
	r.Msg.Question[0].Qtype, r.Msg.Question[0].Qclass = qtype, class
	r.Client.Device = d
	return r
}

// A credential that is not valid learns nothing from the built-in names: each query
// goes on to the control stage, which refuses it (dev-docs/device-agent.md 5.7, 6.3).
func TestUnverifiedDeviceGetsNoBuiltInAnswer(t *testing.T) {
	verify := func(*pipeline.Request) (bool, error) { return false, nil }
	for name, hook := range map[string]func(*pipeline.Request) (bool, error){"refused": verify, "no hook": nil} {
		st := &Stage{NodeID: "node-a", Version: "1.2.3", Device: hook, Lameduck: func() bool { return true }}
		for _, q := range []struct {
			name         string
			qtype, class uint16
		}{
			{"version.bind.", dns.TypeTXT, dns.ClassCHAOS}, {"id.server.", dns.TypeTXT, dns.ClassCHAOS},
			{HealthName, dns.TypeTXT, dns.ClassINET}, {nodehealth.Target("node-a"), dns.TypeTXT, dns.ClassINET},
			{"example.", dns.TypeANY, dns.ClassINET},
		} {
			passed := false
			if _, err := st.Serve(builtin(q.name, q.qtype, q.class, &pipeline.Device{}), func(*pipeline.Request) (*pipeline.Response, error) {
				passed = true
				return nil, nil
			}); err != nil || !passed {
				t.Errorf("%s: %s was answered by the ingress stage (%v)", name, q.name, err)
			}
		}
	}
	st := &Stage{Device: func(*pipeline.Request) (bool, error) { return false, pipeline.ErrServingCapture }}
	if _, err := st.Serve(builtin(HealthName, dns.TypeTXT, dns.ClassINET, &pipeline.Device{}), nil); !errors.Is(err, pipeline.ErrServingCapture) {
		t.Errorf("error %v", err)
	}
}

func TestHealthTextOfDevices(t *testing.T) {
	draining := false
	st := &Stage{NodeID: "node-a", Version: "1.2.3", Epoch: func() uint64 { return 42 }, Lameduck: func() bool { return draining }, Device: func(r *pipeline.Request) (bool, error) {
		return r.Client.Device.Verified(), nil
	}}
	device := func() *pipeline.Device {
		return &pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}
	}
	text := func(r *pipeline.Request) string {
		t.Helper()
		resp, err := st.Serve(r, func(*pipeline.Request) (*pipeline.Response, error) { return nil, pipeline.ErrNoAnswer })
		if err != nil || len(resp.Msg.Answer) != 1 {
			t.Fatalf("%+v, %v", resp, err)
		}
		return resp.Msg.Answer[0].(*dns.TXT).Txt[0]
	}
	if got := text(builtin(HealthName, dns.TypeTXT, dns.ClassINET, nil)); got != "node-a 42" {
		t.Errorf("anonymous: %q", got)
	}
	got := text(builtin(HealthName, dns.TypeTXT, dns.ClassINET, device()))
	if h, ok := deviceproto.ParseHealth(got); !ok || !h.Device || got != "node-a 42 device" {
		t.Errorf("device: %q", got)
	}
	// The name of one node is for the health check of an edge, not for an agent.
	if got := text(builtin(nodehealth.Target("node-a"), dns.TypeTXT, dns.ClassINET, device())); got != "node-a 42" {
		t.Errorf("node name: %q", got)
	}
	if got := text(builtin("version.bind.", dns.TypeTXT, dns.ClassCHAOS, device())); got != "kudurru 1.2.3" {
		t.Errorf("version: %q", got)
	}
	// A draining node says so to a device too, without a text of 5.8.
	draining = true
	resp, err := st.Serve(builtin(HealthName, dns.TypeTXT, dns.ClassINET, device()), nil)
	if err != nil || resp.Msg.Rcode != dns.RcodeServerFailure || resp.Msg.IsEdns0() != nil {
		t.Errorf("draining: %+v, %v", resp, err)
	}
}

// A dnsdist edge forwards the queries of all devices over UDP. Their limit is the one
// of the device, not the one of the network they are on.
func TestDeviceQueriesHaveNoPrefixLimit(t *testing.T) {
	limiter, _ := newLimiter(t, RateLimitConfig{IPv4: map[int]int{32: 1}, Slip: 0})
	st := &Stage{Limiter: limiter, GroupExempt: func(*pipeline.Request) (bool, error) {
		t.Error("the group of a device was asked for the prefix limit")
		return false, nil
	}}
	for range 50 {
		passed := false
		if _, err := st.Serve(builtin("example.", dns.TypeA, dns.ClassINET, &pipeline.Device{}), func(*pipeline.Request) (*pipeline.Response, error) { passed = true; return nil, nil }); err != nil || !passed {
			t.Fatalf("limited: %v", err)
		}
	}
	if limiter.Buckets() != 0 {
		t.Fatal("a device query took a token of its prefix")
	}
}
