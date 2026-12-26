package internalapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
)

// PathDevices is GET /internal/devices: what this node knows about managed devices
// (dev-docs/device-agent.md 9.1), read by the node that answers GET /api/v1/devices.
const PathDevices = "/internal/devices"

// maxDeviceBytes bounds the body of GET /internal/devices.
const maxDeviceBytes = 8 << 20

// ErrDevicesUnsupported is returned by Client.Devices for a peer without the route:
// an older node, or one without a status registry. The caller treats it like a node
// that did not answer.
var ErrDevicesUnsupported = errors.New("internalapi: peer does not serve " + PathDevices)

var errDeviceStatusList = errors.New("malformed device status list")

// DeviceStatusList is the body of GET /internal/devices.
type DeviceStatusList struct {
	// Node is the name of the node that answers.
	Node string `json:"node"`
	// Devices are the entries of its registry in the order of their ID.
	Devices []devicestatus.Entry `json:"devices"`
}

// validate refuses a list with a malformed or repeated ID.
func (l DeviceStatusList) validate() error {
	if len(l.Node) > 256 {
		return errDeviceStatusList
	}
	ids := make(map[string]bool, len(l.Devices))
	for _, e := range l.Devices {
		if !devicecred.ValidID(e.ID) || ids[e.ID] {
			return errDeviceStatusList
		}
		ids[e.ID] = true
	}
	return nil
}

// encode returns the list as JSON. A list above maxDeviceBytes goes without the
// endpoints, gaps and tamper events of the reports, so that the state of every
// device of a very large installation still arrives, and when that is not enough
// without the reports: the versions in one are texts that the device chose. Each try
// ends at the limit, because the caller waits only a moment.
func (l DeviceStatusList) encode() ([]byte, error) {
	for _, shorten := range []func(*devicestatus.Entry){func(*devicestatus.Entry) {}, withoutLists} {
		if data, fits, err := l.encodeWith(shorten, maxDeviceBytes); err != nil || fits {
			return data, err
		}
	}
	data, _, err := l.encodeWith(func(e *devicestatus.Entry) {
		withoutLists(e)
		e.Report, e.ReportedAt = nil, time.Time{}
	}, math.MaxInt)
	return data, err
}

func withoutLists(e *devicestatus.Entry) {
	e.LastSeen = e.LastSeen.Truncate(time.Second)
	e.OutsideSeen = e.OutsideSeen.Truncate(time.Second)
	e.ReportedAt = e.ReportedAt.Truncate(time.Second)
	if e.Report != nil {
		report := *e.Report
		report.Endpoints = []deviceproto.EndpointStatus{}
		report.Gaps = []deviceproto.Gap{}
		report.Tamper = []deviceproto.Tamper{}
		e.Report = &report
	}
}

// encodeWith shortens a copy of each entry and writes it. fits is false when the list
// would be longer than limit.
func (l DeviceStatusList) encodeWith(shorten func(*devicestatus.Entry), limit int) (data []byte, fits bool, err error) {
	entries := make([]json.RawMessage, 0, len(l.Devices))
	size := 0
	for _, e := range l.Devices {
		shorten(&e)
		one, err := json.Marshal(e)
		if err != nil {
			return nil, false, err
		}
		if size += len(one) + 1; size > limit {
			return nil, false, nil
		}
		entries = append(entries, one)
	}
	data, err = json.Marshal(struct {
		Node    string            `json:"node"`
		Devices []json.RawMessage `json:"devices"`
	}{l.Node, entries})
	return data, len(data) <= limit, err
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(statusWriteTimeout))
	w.Header().Set("Cache-Control", "no-store")
	list, err := s.opts.Devices(r.Context())
	var data []byte
	if err == nil && list != nil && r.Context().Err() == nil {
		data, err = list.encode()
	}
	if err != nil || data == nil {
		http.Error(w, "device status unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// Devices fetches GET /internal/devices from addr (host:port). It reads at most 8 MiB
// (ErrTooLarge beyond), refuses a list with a malformed or repeated ID, and returns
// ErrDevicesUnsupported when the peer has no such route. The caller bounds the time
// with ctx, 2 seconds per node.
func (c *Client) Devices(ctx context.Context, addr string) (DeviceStatusList, error) {
	resp, err := c.get(ctx, addr, PathDevices)
	if errors.Is(err, ErrListNotFound) {
		return DeviceStatusList{}, ErrDevicesUnsupported
	}
	if err != nil {
		return DeviceStatusList{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDeviceBytes+1))
	if err != nil {
		return DeviceStatusList{}, err
	}
	if len(data) > maxDeviceBytes {
		return DeviceStatusList{}, ErrTooLarge
	}
	var list DeviceStatusList
	if err := json.Unmarshal(data, &list); err != nil {
		return DeviceStatusList{}, fmt.Errorf("internalapi: decode device status from %s: %w", addr, err)
	}
	if err := list.validate(); err != nil {
		return DeviceStatusList{}, fmt.Errorf("internalapi: device status from %s: %w", addr, err)
	}
	return list, nil
}
