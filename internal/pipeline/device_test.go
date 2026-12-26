package pipeline

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/tracing"
)

// TestDeviceTraceAttributes: a trace says that a managed device asked and not which one,
// has the client address only when it may be recorded, and neither name nor address of a
// query whose credential was refused (dev-docs/device-agent.md 9.2).
func TestDeviceTraceAttributes(t *testing.T) {
	const client = "192.0.2.7"
	wire, id := devicecred.Generate(devicecred.FormHeader)
	cred, ok := devicecred.FromHeaderValue(wire)
	if !ok {
		t.Fatal("not a credential")
	}
	identity := func(address bool) *DeviceIdentity {
		return &DeviceIdentity{ID: "devicedevice", Name: "laptop-of-ada", LogName: "device:laptop-of-ada", CredentialID: id, RecordAddress: address}
	}
	for name, tc := range map[string]struct {
		device                *Device
		question, addr, isDev bool
	}{
		"no credential":    {nil, true, true, false},
		"not checked":      {&Device{Cred: cred}, false, false, false},
		"refused":          {&Device{Cred: cred, Checked: true, Denied: DeviceUnknown}, false, false, false},
		"verified":         {&Device{Cred: cred, Checked: true, Identity: identity(false)}, true, false, true},
		"address recorded": {&Device{Cred: cred, Checked: true, Identity: identity(true)}, true, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.device.AddressRecorded(); got != tc.addr {
				t.Errorf("AddressRecorded %v", got)
			}
			tracer, mem := newTracer(t, 1)
			chain, _ := tracedChain(t, tracer, StatusForwarded)
			chain.SetTracer(tracer, func() (names, clients bool) { return true, true })
			if _, err := chain.Serve(&Request{Msg: tracedQuery(0), Client: Client{Addr: netip.MustParseAddrPort(client + ":5353"), Device: tc.device}}); err != nil {
				t.Fatal(err)
			}
			attrs := map[string]string{}
			for _, span := range waitTraces(t, mem, 1)[0].Spans() {
				for _, a := range span.Attrs {
					if span.Name == tracing.RootName {
						attrs[a.Key] = a.Str
					}
					for _, private := range []string{wire, wire[17:], id, "laptop-of-ada", "devicedevice"} {
						if strings.Contains(a.Str, private) {
							t.Errorf("attribute %s of span %s names the device or its credential", a.Key, span.Name)
						}
					}
				}
			}
			want := map[string]string{}
			if tc.question {
				want["dns.question.name"] = "www.example.org."
			}
			if tc.addr {
				want["client.address"] = client
			}
			if tc.isDev {
				want["kudurru.device"] = "true"
			}
			for _, key := range []string{"dns.question.name", "client.address", "kudurru.device"} {
				if attrs[key] != want[key] {
					t.Errorf("%s = %q, want %q", key, attrs[key], want[key])
				}
			}
		})
	}
}
