package control

import (
	"encoding/hex"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/devicegate"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

// A query with a credential is never decided by the rules for anonymous queries: a
// stage without a gate, and a view on its own, refuse it from everywhere.
func TestDeviceQueryWithoutGateIsRefused(t *testing.T) {
	r := &pipeline.Request{Msg: msg("example.", dns.TypeA, nil), Client: pipeline.Client{Addr: netip.MustParseAddrPort("192.0.2.1:12345")}}
	if got := New(Options{}).Decide(r); got != Allow {
		t.Fatalf("anonymous query: %v", got)
	}
	r.Client.Device = &pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}
	if got := New(Options{}).Decide(r); got != Refuse {
		t.Errorf("without a gate: %v", got)
	}
	if got := viewOf(Options{}).Decide(r); got != Refuse {
		t.Errorf("a view: %v", got)
	}
}

func deviceQuery(from string, d pipeline.Device, m *dns.Msg) *pipeline.Request {
	return &pipeline.Request{Msg: m, Received: time.Now(), Client: pipeline.Client{Addr: netip.MustParseAddrPort(from), Device: &d}}
}

func forward(req *pipeline.Request) (*pipeline.Response, error) {
	return pipeline.Reply(req, dns.RcodeSuccess, pipeline.StatusForwarded), nil
}

// Every row of dev-docs/device-agent.md 6.3: the network of a device does not matter,
// the credential does; the other rules stay.
func TestDeviceAdmission(t *testing.T) {
	ok := pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}
	st := New(Options{AllowedNetworks: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, BlockedQTypes: []uint16{dns.TypeHINFO}, Devices: devicegate.New(devicegate.Options{QPS: 100, Burst: 1000})})
	for _, tc := range []struct {
		name string
		r    *pipeline.Request
		want Action
	}{
		{"anonymous from outside", &pipeline.Request{Msg: msg("example.", dns.TypeA, nil), Client: pipeline.Client{Addr: netip.MustParseAddrPort("203.0.113.9:1")}}, Refuse},
		{"device from outside", deviceQuery("203.0.113.9:1", ok, msg("example.", dns.TypeA, nil)), Allow},
		{"device, blocked type", deviceQuery("10.0.0.1:1", ok, msg("example.", dns.TypeHINFO, nil)), Refuse},
		{"device, malformed", deviceQuery("10.0.0.1:1", ok, msg("example.", 0, nil)), DropSilently},
		{"device, no message", deviceQuery("10.0.0.1:1", ok, nil), DropSilently},
		{"refused credential from an allowed network", deviceQuery("10.0.0.1:1", pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown}, msg("example.", dns.TypeA, nil)), Refuse},
		{"refused credential from loopback", deviceQuery("127.0.0.1:1", pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown}, msg("example.", dns.TypeA, nil)), Refuse},
		{"credential that nobody checked", deviceQuery("10.0.0.1:1", pipeline.Device{}, msg("example.", dns.TypeA, nil)), Refuse},
	} {
		if got := st.Decide(tc.r); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	// A view that replaces the rules keeps the gate of the stage.
	if err := st.Replace(viewOf(Options{})); err != nil {
		t.Fatal(err)
	}
	if got := st.Decide(deviceQuery("203.0.113.9:1", ok, msg("example.", dns.TypeA, nil))); got != Allow {
		t.Errorf("after a reload: %v", got)
	}
}

// Every row of dev-docs/device-agent.md 5.8.
func TestDeviceRefusals(t *testing.T) {
	now := time.Now()
	limited := New(Options{Devices: devicegate.New(devicegate.Options{QPS: 1, Burst: 1})})
	ok := pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}
	drain := deviceQuery("192.0.2.1:1", ok, msg("example.", dns.TypeA, nil))
	drain.Received = now
	if resp, err := limited.Serve(drain, forward); err != nil || resp.Status != pipeline.StatusForwarded {
		t.Fatalf("first query: %+v, %v", resp, err)
	}
	st := New(Options{Devices: devicegate.New(devicegate.Options{})})
	for want, tc := range map[deviceproto.Refusal]struct {
		st *Stage
		d  pipeline.Device
	}{
		deviceproto.RefusalUnknown:     {st, pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown}},
		deviceproto.RefusalDisabled:    {st, pipeline.Device{Checked: true, Denied: pipeline.DeviceDisabled}},
		deviceproto.RefusalPending:     {st, pipeline.Device{Checked: true, Denied: pipeline.DevicePending}},
		deviceproto.RefusalExpired:     {st, pipeline.Device{Checked: true, Denied: pipeline.DeviceExpired}},
		deviceproto.RefusalUnavailable: {st, pipeline.Device{Checked: true, Denied: pipeline.DeviceUnavailable}},
		deviceproto.RefusalRateLimited: {limited, ok},
	} {
		for _, edns := range []bool{true, false} {
			r := deviceQuery("192.0.2.1:1", tc.d, msg("example.", dns.TypeA, func(m *dns.Msg) {
				if edns {
					m.SetEdns0(1232, true)
				}
			}))
			r.Received = now
			resp, err := tc.st.Serve(r, func(*pipeline.Request) (*pipeline.Response, error) {
				t.Errorf("%s: the query passed", want)
				return nil, nil
			})
			if err != nil || resp.Status != pipeline.StatusRefusedACL || len(resp.Msg.Answer) != 0 {
				t.Fatalf("%s: %+v, %v", want, resp, err)
			}
			opt := resp.Msg.IsEdns0()
			if (opt != nil) != edns {
				t.Fatalf("%s: OPT %v for a query with EDNS %v", want, opt, edns)
			}
			if !edns {
				if rcode, _ := want.Answer(); resp.Msg.Rcode != rcode {
					t.Errorf("%s: rcode %d", want, resp.Msg.Rcode)
				}
				continue
			}
			ede, _ := opt.Option[0].(*dns.EDNS0_EDE)
			if got, ok := deviceproto.ParseRefusal(resp.Msg.Rcode, ede.InfoCode, ede.ExtraText); !ok || got != want || len(opt.Option) != 1 || !opt.Do() {
				t.Errorf("%s: rcode %d, EDE %+v", want, resp.Msg.Rcode, ede)
			}
		}
	}
}

// The published example of dev-docs/device-agent.md 5.8. Only RA and AA are not
// significant.
func TestDeviceRefusalOnTheWire(t *testing.T) {
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	q := new(dns.Msg)
	if err := q.Unpack(unhex("000001000001000000000001076578616d706c6503636f6d000001000100002904d0000000000000")); err != nil {
		t.Fatal(err)
	}
	st := New(Options{Devices: devicegate.New(devicegate.Options{})})
	resp, err := st.Serve(deviceQuery("192.0.2.1:1", pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown}, q), forward)
	if err != nil {
		t.Fatal(err)
	}
	resp.Msg.RecursionAvailable, resp.Msg.Authoritative = false, false
	got, err := resp.Msg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	const want = "000081050001000000000001076578616d706c6503636f6d000001000100002904d000000000001c000f001800126b7564757272753a6465766963652d756e6b6e6f776e"
	if hex.EncodeToString(got) != want {
		t.Fatalf("got  %x\nwant %s", got, want)
	}
}

// Refused credentials beyond the limit of a source are not answered at all; a valid
// one from the same source is.
func TestDeviceFailuresAreDropped(t *testing.T) {
	st := New(Options{Devices: devicegate.New(devicegate.Options{QPS: 100, Burst: 100})})
	now := time.Now()
	serve := func(d pipeline.Device) error {
		r := deviceQuery("192.0.2.1:1", d, msg("example.", dns.TypeA, nil))
		r.Received = now
		_, err := st.Serve(r, forward)
		return err
	}
	for i := range 100 {
		err := serve(pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown})
		if dropped := errors.Is(err, pipeline.ErrDrop); dropped != (i >= devicegate.FailuresPerMinute) {
			t.Fatalf("failure %d: %v", i+1, err)
		}
		if err := serve(pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}); err != nil {
			t.Fatalf("a valid device after %d failures: %v", i+1, err)
		}
	}
}

func TestDeviceExemptGroup(t *testing.T) {
	asked := 0
	st := New(Options{Devices: devicegate.New(devicegate.Options{QPS: 1, Burst: 1}), DeviceExempt: func(r *pipeline.Request) (bool, error) {
		asked++
		if !r.Client.Device.Verified() {
			t.Error("asked for a refused credential")
		}
		return true, nil
	}})
	for range 10 {
		if got := st.Decide(deviceQuery("192.0.2.1:1", pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}, msg("example.", dns.TypeA, nil))); got != Allow {
			t.Fatalf("exempt device: %v", got)
		}
	}
	st.Decide(deviceQuery("192.0.2.1:1", pipeline.Device{Checked: true, Denied: pipeline.DeviceUnknown}, msg("example.", dns.TypeA, nil)))
	if asked != 10 {
		t.Fatalf("asked %d times", asked)
	}
	broken := errors.New("no capture")
	st = New(Options{Devices: devicegate.New(devicegate.Options{}), DeviceExempt: func(*pipeline.Request) (bool, error) { return false, broken }})
	r := deviceQuery("192.0.2.1:1", pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}, msg("example.", dns.TypeA, nil))
	if _, err := st.Serve(r, forward); !errors.Is(err, broken) {
		t.Fatalf("error %v", err)
	}
}
