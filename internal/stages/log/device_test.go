package log

import (
	"bytes"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/metrics"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
)

func deviceRequest(d *pipeline.Device) *pipeline.Request {
	req := request("www.example.com.", dns.TypeA)
	req.Client.Proto, req.Client.ClientID, req.Client.Device = pipeline.ProtoDoH, "", d
	opt := req.Msg.SetEdns0(1232, true).IsEdns0()
	opt.Option = append(opt.Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 24, Address: net.ParseIP("192.168.1.0").To4()})
	return req
}

// A verified device is logged by name; without devices.recordAddress nothing says
// where it was, in the raw messages either (dev-docs/device-agent.md 9.2).
func TestDeviceEvent(t *testing.T) {
	_, wire := devicetest.New(t, "danas-laptop", "default/default", devicecred.FormHeader)
	for _, address := range []bool{true, false} {
		d := &pipeline.Device{Cred: devicetest.Presented(t, wire), Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23", Name: "danas-laptop", LogName: "device:danas-laptop", RecordAddress: address}}
		rec := &wireRecorder{retain: true}
		req := deviceRequest(d)
		resp := reply(req, dns.RcodeSuccess, "www.example.com. 60 IN A 192.0.2.1")
		resp.Extra = append(resp.Extra, dns.Copy(req.Msg.IsEdns0()))
		(&Observer{Node: "node-a", Collector: rec}).Observe(req, &pipeline.Response{Msg: resp, Status: pipeline.StatusForwarded}, nil, time.Millisecond)
		if len(rec.events) != 1 {
			t.Fatalf("%d events", len(rec.events))
		}
		ev := rec.events[0]
		if ev.ClientName != "device:danas-laptop" || ev.ClientGroup != "kids" || ev.Name != "www.example.com." || !ev.Flags.DO {
			t.Errorf("address %v: event %+v", address, ev)
		}
		subnet := []byte{0, 8, 0, 7, 0, 1, 24, 0, 192, 168, 1}
		inWire := bytes.Contains(ev.Wire.Query, subnet) && bytes.Contains(ev.Wire.Response, subnet)
		if address {
			if ev.Client != netip.MustParseAddr("192.168.1.10") || ev.ClientPort != 5353 || ev.Wire.ClientPort != 5353 || !ev.Flags.ECS || !inWire {
				t.Errorf("event %+v", ev)
			}
			continue
		}
		if ev.Client != netip.IPv4Unspecified() || ev.ClientPort != 0 || ev.Wire.ClientPort != 0 || ev.Flags.ECS || ev.ECS.IsValid() {
			t.Errorf("without address: event %+v", ev)
		}
		if bytes.Contains(ev.Wire.Query, subnet[4:]) || bytes.Contains(ev.Wire.Response, subnet[4:]) || len(ev.Wire.Query) == 0 {
			t.Error("the raw messages hold the client subnet")
		}
		if opt := req.Msg.IsEdns0(); len(opt.Option) != 1 {
			t.Error("the request was changed")
		}
	}
}

// A refused credential is counted and never logged.
func TestRefusedDeviceIsNotLogged(t *testing.T) {
	for name, d := range map[string]*pipeline.Device{
		"unknown": {Checked: true, Denied: pipeline.DeviceUnknown}, "disabled": {Checked: true, Denied: pipeline.DeviceDisabled},
		"unavailable": {Checked: true, Denied: pipeline.DeviceUnavailable}, "never checked": {},
	} {
		rec := &wireRecorder{retain: true}
		m := metrics.NewDNS(prometheus.NewRegistry())
		req := deviceRequest(d)
		(&Observer{Node: "node-a", Collector: rec, Metrics: m}).Observe(req, &pipeline.Response{Msg: reply(req, dns.RcodeRefused), Status: pipeline.StatusRefusedACL}, nil, time.Millisecond)
		if len(rec.events) != 0 || rec.asked != 0 {
			t.Errorf("%s: logged", name)
		}
		if n := testutil.CollectAndCount(m.Responses); n != 1 {
			t.Errorf("%s: %d response series", name, n)
		}
	}
}

// The policy of its group can keep a device out of the log. Such an event is marked for
// the collector, also when the ingress stage answered the query, and holds no address
// that devices.recordAddress hides. A refused credential is not even asked about.
func TestDeviceOfAnExcludedGroup(t *testing.T) {
	off := false
	none := &policy.Decision{Policy: "default/private", QueryLog: &off}
	for _, early := range []bool{true, false} {
		rec, decided := &rawRouteRecorder{enabled: true}, 0
		o := &Observer{Node: "node-a", Collector: rec, Decide: func(*pipeline.Request) *policy.Decision { decided++; return none }}
		req := deviceRequest(&pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{Name: "laptop", LogName: "device:laptop"}})
		if !early {
			req.Policy = none
		}
		o.Observe(req, &pipeline.Response{Msg: reply(req, dns.RcodeSuccess), Status: pipeline.StatusForwarded}, nil, time.Millisecond)
		if len(rec.events) != 1 || (decided == 1) != early {
			t.Fatalf("early %v: %d events, %d decisions", early, len(rec.events), decided)
		}
		if ev := rec.events[0]; !ev.Excluded || ev.Wire != nil || ev.Client != netip.IPv4Unspecified() || ev.ClientPort != 0 {
			t.Errorf("early %v: event %+v", early, ev)
		}
		decided = 0
		req = deviceRequest(&pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown})
		o.Observe(req, &pipeline.Response{Msg: reply(req, dns.RcodeRefused), Status: pipeline.StatusRefusedACL}, nil, time.Millisecond)
		if len(rec.events) != 1 || decided != 0 {
			t.Errorf("a refused device: %d events, %d decisions", len(rec.events), decided)
		}
	}
}
