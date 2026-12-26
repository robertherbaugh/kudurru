package devices

import (
	"context"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
	"github.com/robertherbaugh/kudurru/internal/license"
)

// fleet is what all nodes know about the devices, merged (dev-docs/device-agent.md 9.1).
type fleet struct {
	devices map[string]sighting
	nodes   []api.DeviceNode
	partial bool
}

type sighting struct {
	devicestatus.Entry
	node string // that saw the device last
}

func (s *Service) fleet(ctx context.Context) fleet {
	out := fleet{devices: map[string]sighting{}, nodes: []api.DeviceNode{}}
	if s.opts.Status == nil {
		return out
	}
	for _, n := range s.opts.Status(ctx) {
		node := api.DeviceNode{Node: n.Node, OK: n.Err == nil}
		if n.Err != nil {
			node.Error, out.partial = n.Err.Error(), true
		}
		out.nodes = append(out.nodes, node)
		for _, e := range n.Devices {
			have, ok := out.devices[e.ID]
			if !ok {
				out.devices[e.ID] = sighting{Entry: e, node: n.Node}
				continue
			}
			from := have.node
			if e.LastSeen.After(have.LastSeen) {
				from = n.Node
			}
			out.devices[e.ID] = sighting{Entry: have.Merge(e), node: from}
		}
	}
	return out
}

// status is the merged status of one device in the form of the API, nil when no node
// has seen it.
func (f fleet) status(id string) *api.DeviceStatus {
	e, ok := f.devices[id]
	if !ok {
		return nil
	}
	out := &api.DeviceStatus{
		LastSeen: e.LastSeen, Address: e.Address, Transport: e.Transport, Node: e.node,
		Endpoints: []api.DeviceEndpointStatus{}, Gaps: []api.DeviceGap{}, Tamper: []api.DeviceTamper{},
	}
	r := e.Report
	if r == nil {
		return out
	}
	out.AgentVersion, out.OSVersion = r.AgentVersion, r.OSVersion
	out.Protection, out.Reason, out.Strict, out.Endpoint = string(r.Protection), string(r.Reason), string(r.Strict), r.Endpoint
	since := r.Since.Time()
	out.Since = &since
	for _, x := range r.Endpoints {
		out.Endpoints = append(out.Endpoints, api.DeviceEndpointStatus{ID: x.ID, OK: x.OK, Reason: string(x.Reason), CheckedAt: x.CheckedAt.Time()})
	}
	for _, x := range r.Gaps {
		out.Gaps = append(out.Gaps, api.DeviceGap{From: x.From.Time(), To: x.To.Time(), Reason: string(x.Reason)})
	}
	for _, x := range r.Tamper {
		out.Tamper = append(out.Tamper, api.DeviceTamper{At: x.At.Time(), Kind: string(x.Kind)})
	}
	return out
}

// info describes one device. It has no field for a digest.
func (f fleet) info(d *devicev1.Device) api.DeviceInfo {
	s := &d.Spec
	out := api.DeviceInfo{
		ID: d.Name, Name: s.Name, DisplayName: s.DisplayName, Owner: s.Owner, Group: s.Group, State: string(s.State), Kind: s.Kind,
		Platform: s.Platform, EnrolledAt: s.EnrolledAt.UTC(), EnrolledVia: s.EnrolledVia, ApprovedBy: s.ApprovedBy,
		Credentials: []api.DeviceCredentialInfo{}, UID: string(d.UID), ResourceVersion: d.ResourceVersion, Status: f.status(d.Name),
	}
	for _, c := range s.Credentials {
		info := api.DeviceCredentialInfo{ID: c.ID, Form: c.Form, CreatedAt: c.CreatedAt.UTC()}
		if c.ExpiresAt != nil {
			end := c.ExpiresAt.UTC()
			info.ExpiresAt = &end
		}
		out.Credentials = append(out.Credentials, info)
	}
	return out
}

// outside is the newest proof that a device reached this server from outside. The
// endpoint is what that device reports, so it is named only when it is a public one.
func (f fleet) outside(public map[string]bool) api.DeviceOutside {
	var out api.DeviceOutside
	var newest time.Time
	for _, e := range f.devices {
		if !e.OutsideSeen.After(newest) {
			continue
		}
		newest = e.OutsideSeen
		at := newest.UTC()
		out = api.DeviceOutside{LastSeen: &at}
		if e.Report != nil && public[e.Report.Endpoint] {
			out.Endpoint = e.Report.Endpoint
		}
	}
	return out
}

// seats says whether another device can be enrolled.
func (s *Service) seats(devices []*devicev1.Device) api.DeviceSeats {
	st := s.opts.License.Status()
	out := api.DeviceSeats{Allowed: st.Allows(license.FeatureDevices), Limit: st.Devices}
	for _, d := range devices {
		if d.Counts() {
			out.InUse++
		}
	}
	switch {
	case out.Allowed && out.InUse >= out.Limit:
		out.Reason = api.DeviceSeatsLimitReached
	case out.Allowed:
	case st.State == license.StateExpired:
		out.Reason = api.DeviceSeatsExpired
	case st.State == license.StateInvalid:
		out.Reason = api.DeviceSeatsInvalid
	case st.State == license.StateCommunity || st.State == "":
		out.Reason = api.DeviceSeatsNoLicense
	default:
		out.Reason = api.DeviceSeatsNotIncluded
	}
	return out
}
