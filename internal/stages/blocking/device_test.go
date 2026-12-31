package blocking

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/miekg/dns"

	engine "github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
)

// deviceAt is a query of the verified device danas-laptop from an address of the LAN.
func deviceAt(ix *policy.Index, from, name string, qtype uint16) *pipeline.Request {
	r := &pipeline.Request{Msg: query(name, qtype, true), Received: time.Now(), Client: pipeline.Client{
		Addr: netip.MustParseAddrPort(from + ":5000"), Names: []string{"danas-laptop.devices.internal"}, IdentityCaptured: true,
	}}
	r.Policy = ix.SelectPolicy(r.Client, r.Received)
	r.Client.Device = &pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}}
	return r
}

// The block page has a LAN address, so a device gets zeroIP instead, wherever the
// mode comes from (dev-docs/device-agent.md 6.2).
func TestDeviceGetsNoBlockPage(t *testing.T) {
	ix := fixture(t)
	c := newChain(t, ix, Options{DefaultResponse: "blockPage", BlockPageV4: netip.MustParseAddr("192.0.2.80"), BlockPageV6: netip.MustParseAddr("2001:db8::80")})
	next := func(*pipeline.Request) (*pipeline.Response, error) { return nil, pipeline.ErrNoAnswer }
	for qtype, want := range map[uint16]string{dns.TypeA: "x.ads.example.\t600\tIN\tA\t0.0.0.0", dns.TypeAAAA: "x.ads.example.\t600\tIN\tAAAA\t::"} {
		resp, err := c.stage.Serve(deviceAt(ix, "10.0.0.5", "x.ads.example.", qtype), next)
		if err != nil || !slices.Equal(answers(resp.Msg), []string{want}) || resp.Status != pipeline.StatusBlockedList {
			t.Errorf("%s: %+v, %v", dns.TypeToString[qtype], resp, err)
		}
	}
	anonymous := deviceAt(ix, "10.0.0.5", "x.ads.example.", dns.TypeA)
	anonymous.Client.Device = nil
	if resp, err := c.stage.Serve(anonymous, next); err != nil || !slices.Equal(answers(resp.Msg), []string{"x.ads.example.\t600\tIN\tA\t192.0.2.80"}) {
		t.Errorf("anonymous client: %+v, %v", resp, err)
	}
}

// A $client rule for an address means a host of the LAN and never a device; a rule for
// the name of the device means the device.
func TestDeviceMatchesClientRulesByName(t *testing.T) {
	ix := modifierIndex(t, "||address.example^$client=192.0.2.1", "||network.example^$client=192.0.2.0/24", "||name.example^$client=danas-laptop.devices.internal")
	st := newChain(t, ix, Options{Context: ruleContextOfServe}).stage
	forwarded := func(r *pipeline.Request) (*pipeline.Response, error) {
		return pipeline.Reply(r, dns.RcodeSuccess, pipeline.StatusForwarded), nil
	}
	for name, blocked := range map[string]struct{ device, host bool }{
		"address.example.": {false, true}, "network.example.": {false, true}, "name.example.": {true, false},
	} {
		device := deviceAt(ix, "192.0.2.1", name, dns.TypeA)
		host := deviceAt(ix, "192.0.2.1", name, dns.TypeA)
		host.Client.Device, host.Client.Names = nil, nil
		for who, tc := range map[string]struct {
			r    *pipeline.Request
			want bool
		}{"device": {device, blocked.device}, "host": {host, blocked.host}} {
			resp, err := st.Serve(tc.r, forwarded)
			if err != nil || (resp.Status != pipeline.StatusForwarded) != tc.want {
				t.Errorf("%s asks for %s: %v, %v; want blocked %v", who, name, resp.Status, err, tc.want)
			}
		}
	}
}

// ruleContextOfServe is the Context option of cmd/kudurru. It fills in the client
// address, which must not come back into a device's rules through it.
func ruleContextOfServe(req *pipeline.Request) engine.Context {
	return engine.Context{ClientIP: req.Client.Addr.Addr(), ClientID: req.Client.ClientID, ClientNames: req.Client.Names, Tags: req.Client.Tags}
}
