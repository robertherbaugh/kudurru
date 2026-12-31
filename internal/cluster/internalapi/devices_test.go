package internalapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
)

// deviceID returns a well-formed device ID for a number.
func deviceID(i int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz234567"
	id := []byte("aaaaaaaaaaaa")
	for at := len(id) - 1; i > 0; at-- {
		id[at] = alphabet[i%32]
		i /= 32
	}
	return string(id)
}

func deviceEntry(id string, now time.Time) devicestatus.Entry {
	at := deviceproto.NewTime(now)
	e := devicestatus.Entry{
		ID: id, LastSeen: now, Address: "2001:db8:1111:2222:3333:4444:5555:6666", Transport: "doh3",
		OutsideSeen: now, ReportedAt: now,
		Report: &deviceproto.Status{
			AgentVersion: "1.2.3", OSVersion: "Debian GNU/Linux 12", Protection: deviceproto.ProtectionProtected,
			Reason: deviceproto.ReasonNone, Since: at, Strict: deviceproto.StrictOff, Endpoint: "e1",
			Endpoints: []deviceproto.EndpointStatus{{ID: "e1", OK: true, Reason: deviceproto.EndpointOK, CheckedAt: at}},
			Gaps:      []deviceproto.Gap{},
			Tamper:    []deviceproto.Tamper{},
		},
	}
	for i := range devicestatus.MaxGaps {
		e.Report.Gaps = append(e.Report.Gaps, deviceproto.Gap{From: deviceproto.NewTime(now.Add(time.Duration(i) * time.Minute)), To: at, Reason: deviceproto.ReasonNoNetwork})
	}
	return e
}

// TestServerDevices: the real TLS server gives the entries of the registry, asks for
// the cluster token, answers 503 while the status is unavailable and 404 without a
// registry (dev-docs/device-agent.md 9.1).
func TestServerDevices(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 5e8, time.UTC)
	list := &DeviceStatusList{Node: "node-a", Devices: []devicestatus.Entry{deviceEntry(deviceID(1), now), {ID: deviceID(2), LastSeen: now}}}
	var failure error
	n := startNode(t, CredentialOptions{Key: key(9), NodeName: "node-a"}, ServerOptions{
		Devices: func(context.Context) (*DeviceStatusList, error) { return list, failure },
	})
	got, err := n.client.Devices(context.Background(), n.addr)
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(list)
	received, _ := json.Marshal(got)
	if string(sent) != string(received) {
		t.Fatalf("received %s, sent %s", received, sent)
	}

	list = &DeviceStatusList{Node: "node-a"}
	if got, err := n.client.Devices(context.Background(), n.addr); err != nil || got.Devices == nil || len(got.Devices) != 0 {
		t.Fatalf("an empty registry: %+v, %v", got, err)
	}
	for name, bad := range map[string][]devicestatus.Entry{
		"malformed ID": {{ID: "x"}},
		"repeated ID":  {{ID: deviceID(1)}, {ID: deviceID(1)}},
	} {
		list = &DeviceStatusList{Node: "node-a", Devices: bad}
		if _, err := n.client.Devices(context.Background(), n.addr); !errors.Is(err, errDeviceStatusList) {
			t.Errorf("%s: %v", name, err)
		}
	}

	list = nil
	if _, err := n.client.Devices(context.Background(), n.addr); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("without a list: %v", err)
	}
	list, failure = &DeviceStatusList{}, errors.New("secret detail")
	if _, err := n.client.Devices(context.Background(), n.addr); err == nil || !strings.Contains(err.Error(), "503") || strings.Contains(err.Error(), "secret") {
		t.Errorf("after an error: %v", err)
	}

	other := startNode(t, CredentialOptions{Key: key(8), NodeName: "node-x"}, ServerOptions{})
	if _, err := other.client.Devices(context.Background(), n.addr); err == nil {
		t.Error("a client with another cluster key was served")
	}
	old := startNode(t, CredentialOptions{Key: key(9), NodeName: "node-c"}, ServerOptions{})
	if _, err := old.client.Devices(context.Background(), old.addr); !errors.Is(err, ErrDevicesUnsupported) {
		t.Errorf("without Devices: %v", err)
	}
	if routeOf(PathDevices) != "devices" {
		t.Error("the metric has no name for the route")
	}
}

// TestServerDevicesLarge: the status of 20,000 devices arrives below the limit,
// without the lists of the reports when they do not fit.
func TestServerDevicesLarge(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 123456789, time.UTC)
	list := &DeviceStatusList{Node: "node-a"}
	for i := range 20000 {
		list.Devices = append(list.Devices, deviceEntry(deviceID(i), now))
	}
	n := startNode(t, CredentialOptions{Key: key(9), NodeName: "node-a"}, ServerOptions{
		Devices: func(context.Context) (*DeviceStatusList, error) { return list, nil },
	})
	got, err := n.client.Devices(context.Background(), n.addr)
	if err != nil {
		t.Fatal(err)
	}
	last := got.Devices[len(got.Devices)-1]
	if len(got.Devices) != 20000 || last.Report == nil || last.Report.Protection != deviceproto.ProtectionProtected || last.Address == "" || len(last.Report.Gaps) != 0 {
		t.Fatalf("%d entries, the last is %+v", len(got.Devices), last)
	}
	if len(list.Devices[0].Report.Gaps) != devicestatus.MaxGaps {
		t.Error("the entries of the registry were changed")
	}
}

// TestClientDevicesTooLarge: a peer cannot make the reader hold more than the limit.
func TestClientDevicesTooLarge(t *testing.T) {
	n := startNode(t, CredentialOptions{Key: key(9), NodeName: "node-a"}, ServerOptions{
		Devices: func(context.Context) (*DeviceStatusList, error) {
			return &DeviceStatusList{Node: strings.Repeat("a", maxDeviceBytes)}, nil
		},
	})
	if _, err := n.client.Devices(context.Background(), n.addr); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
}

// TestServerDevicesLongest: also when every device reports the longest values, and
// those that JSON makes six times as long, the state of each device arrives.
func TestServerDevicesLongest(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 123456789, time.UTC)
	for name, version := range map[string]string{"long": strings.Repeat("9", deviceproto.MaxVersion), "escaped": strings.Repeat("<", deviceproto.MaxVersion)} {
		list := &DeviceStatusList{Node: "node-a"}
		for i := range 20000 {
			e := deviceEntry(deviceID(i), now)
			e.Report.AgentVersion, e.Report.OSVersion, e.Report.Endpoint = version, version, strings.Repeat("e", 32)
			e.Report.Protection, e.Report.Reason = deviceproto.ProtectionTrustedNetwork, deviceproto.ReasonCaptivePortal
			list.Devices = append(list.Devices, e)
		}
		n := startNode(t, CredentialOptions{Key: key(9), NodeName: "node-a"}, ServerOptions{
			Devices: func(context.Context) (*DeviceStatusList, error) { return list, nil },
		})
		got, err := n.client.Devices(context.Background(), n.addr)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		last := got.Devices[len(got.Devices)-1]
		if len(got.Devices) != 20000 || last.LastSeen.IsZero() || last.Address == "" {
			t.Errorf("%s: %d entries, the last is %+v", name, len(got.Devices), last)
		}
	}
}
