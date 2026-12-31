package devices

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// The reasons of the messages about devices in GET /info/messages
// (dev-docs/device-agent.md 7.3 and 10.4).
const (
	ReasonListenerFailed     = "DevicesListenerFailed"
	ReasonPublicUnverified   = "DevicesPublicEndpointUnverified"
	ReasonClosedWithoutAway  = "DevicesClosedWithoutPublicEndpoint"
	ReasonOverLimit          = "DevicesOverLimit"
	ReasonNotLicensed        = "DevicesNotLicensed"
	diagnosisSource          = "devices"
	maxGroupsInOneMessage    = 5
	listenerPortExplanation  = "Port 8443 is also used by network controllers and other services. Stop the other program, or give the devices listener another address with listeners.devices.address, publish that port and change devices.endpoints. This node tries again every 30 seconds."
	publicEndpointInstructed = "Turn off Wi-Fi on one laptop and use a phone's hotspot; this message goes away when its first query arrives. When it stays, check the port forwarding of the router and the public address."
)

// Diagnose returns what an administrator should know about devices on this node: for
// GET /info/messages. It never fails: what cannot be read is reported elsewhere.
func (s *Service) Diagnose(ctx context.Context) []api.DiagnosisMessage {
	var out []api.DiagnosisMessage
	if s.opts.Listener != nil {
		if m, ok := ListenerMessage(s.opts.Listener()); ok {
			out = append(out, m)
		}
	}
	devices, err := readDevices(ctx, s.opts.Reader)
	if err != nil {
		return out
	}
	if m, ok := seatsMessage(s.seats(devices), s.opts.License.Status()); ok {
		out = append(out, m)
	}
	cfg, err := s.opts.Settings(ctx)
	if err != nil || !cfg.Devices.Enabled {
		return out
	}
	endpoints := cfg.DeviceEndpoints()
	if !hasPublic(endpoints) {
		if groups, err := s.closedGroups(ctx); err == nil && len(groups) > 0 {
			out = append(out, closedMessage(groups))
		}
		return out
	}
	// The other nodes are asked only for this, and only while there is a device that
	// could have come from outside.
	if len(devices) > 0 && s.fleet(ctx).outside(nil).LastSeen == nil {
		var names []string
		for _, e := range endpoints {
			if e.Scope == deviceproto.ScopePublic {
				names = append(names, endpointHost(e.DNS))
			}
		}
		address, verb := "the address ", "works"
		if len(names) > 1 {
			address, verb = "the addresses ", "work"
		}
		out = append(out, api.DiagnosisMessage{Severity: "info", Source: diagnosisSource, Reason: ReasonPublicUnverified,
			Message: "No device has reached this server from outside yet, so nothing proves that " + address + strings.Join(names, ", ") + " " + verb + ".",
			Hint:    publicEndpointInstructed})
	}
	return out
}

// endpointHost is the address of an endpoint as a person knows it. The ID of an endpoint
// is a word that the dashboard chose.
func endpointHost(link string) string {
	if u, err := url.Parse(link); err == nil && u.Host != "" {
		return u.Host
	}
	return link
}

// ListenerMessage is the message about a devices listener that could not start. It names
// the option for the address, because the usual cause is a port that is taken.
func ListenerMessage(state api.DeviceListenerState) (api.DiagnosisMessage, bool) {
	if state.State != api.DeviceListenerFailed {
		return api.DiagnosisMessage{}, false
	}
	return api.DiagnosisMessage{Severity: "error", Source: diagnosisSource, Reason: ReasonListenerFailed,
		Message: fmt.Sprintf("The devices listener on %s is not running: %s", state.Address, state.Error), Hint: listenerPortExplanation}, true
}

// seatsMessage says that more devices exist than the license covers. They keep working.
func seatsMessage(seats api.DeviceSeats, st license.Status) (api.DiagnosisMessage, bool) {
	m := api.DiagnosisMessage{Severity: "warning", Source: "license",
		Hint: "Enter a license that covers more devices on the License page, or revoke devices that are no longer used."}
	subject, outcome := fmt.Sprintf("%d devices are", seats.InUse), "They keep working"
	if seats.InUse == 1 {
		subject, outcome = "1 device is", "It keeps working"
	}
	switch {
	case seats.InUse == 0 || seats.InUse <= st.Devices:
		return api.DiagnosisMessage{}, false
	case st.Devices == 0:
		m.Reason = ReasonNotLicensed
		m.Message = fmt.Sprintf("%s enrolled and the license covers none. %s; new devices cannot be enrolled.", subject, outcome)
	default:
		m.Reason = ReasonOverLimit
		m.Message = fmt.Sprintf("%s enrolled and the license covers %d. %s; new devices cannot be enrolled.", subject, st.Devices, outcome)
	}
	return m, true
}

// closedGroups returns the names of the groups that answer nothing without the server.
func (s *Service) closedGroups(ctx context.Context) ([]string, error) {
	list, err := s.opts.Reader.List(ctx, kindGroup, store.ListOptions{})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, o := range list.Items {
		if g, ok := o.(*v1alpha1.ClientGroup); ok && !v1alpha1.IsDisabled(g) && closed(g.Spec.Devices) {
			out = append(out, g.Namespace+"/"+g.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func closedMessage(groups []string) api.DiagnosisMessage {
	m := api.DiagnosisMessage{Severity: "warning", Source: diagnosisSource, Reason: ReasonClosedWithoutAway,
		Hint: "Add an endpoint with scope public to devices.endpoints, or let the group fall back to the DNS of the network (spec.devices.failMode: open)."}
	if len(groups) == 1 {
		m.Object = "ClientGroup/" + groups[0]
	}
	shown := groups
	if len(shown) > maxGroupsInOneMessage {
		shown = shown[:maxGroupsInOneMessage]
	}
	names := strings.Join(shown, ", ")
	if more := len(groups) - len(shown); more > 0 {
		names = fmt.Sprintf("%s and %d more", names, more)
	}
	m.Message = "No endpoint is public, and these client groups answer no names without the server: " + names + ". Away from home their devices have no DNS at all."
	return m
}
