package api

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

// A device uses the DNS of a trusted network and leaves kudurru out. The proof of such a
// network is an address that answers only inside of it. The endpoints of this server are
// what a device reaches from everywhere, so one of them would make every network a trusted
// one (dev-docs/device-agent.md 11.6). Both writes that can bring the two together are
// checked: that of the client group and that of devices.endpoints.

// deviceEndpointHosts are the hosts and fixed addresses of devices.endpoints, with the ID
// of the endpoint that has them.
func deviceEndpointHosts(cfg *config.Config) map[string]string {
	hosts := map[string]string{}
	add := func(host, id string) {
		if host = plainHost(host); host != "" && hosts[host] == "" {
			hosts[host] = id
		}
	}
	for _, e := range cfg.DeviceEndpoints() {
		for _, raw := range []string{e.DNS, e.API} {
			if u, err := url.Parse(raw); err == nil {
				add(u.Hostname(), e.ID)
			}
		}
		for _, address := range e.Addresses {
			add(address, e.ID)
		}
	}
	return hosts
}

// plainHost gives two spellings of one host the same form.
func plainHost(host string) string {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap().WithZone("").String()
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// trustedEndpoint returns the first trusted network of a group whose url is one of hosts,
// and the endpoint it is.
func trustedEndpoint(hosts map[string]string, group *public.ClientGroup) (network public.DeviceTrustedNetwork, endpoint string) {
	if len(hosts) == 0 || group.Spec.Devices == nil {
		return network, ""
	}
	for _, n := range group.Spec.Devices.TrustedNetworks {
		if u, err := url.Parse(n.URL); err == nil {
			if id := hosts[plainHost(u.Hostname())]; id != "" {
				return n, id
			}
		}
	}
	return network, ""
}

// checkTrustedNetworks refuses a client group with a trusted network at an endpoint of
// this server. Every other object passes.
func checkTrustedNetworks(cfg *config.Config, obj store.Object) error {
	group, ok := obj.(*public.ClientGroup)
	if !ok || cfg == nil {
		return nil
	}
	if n, id := trustedEndpoint(deviceEndpointHosts(cfg), group); id != "" {
		return errInvalid("spec.devices.trustedNetworks: the url of %q is the endpoint %q of this server, which devices reach from every network; use a host that answers only inside that network", n.Name, id)
	}
	return nil
}

// checkEndpointNetworks refuses endpoints that a stored client group names as the proof of
// a trusted network. list visits every client group.
func checkEndpointNetworks(cfg *config.Config, list func(visit func(store.Object)) error) error {
	hosts := deviceEndpointHosts(cfg)
	if len(hosts) == 0 {
		return nil
	}
	var refusal error
	err := list(func(obj store.Object) {
		group, ok := obj.(*public.ClientGroup)
		if !ok || refusal != nil {
			return
		}
		if n, id := trustedEndpoint(hosts, group); id != "" {
			refusal = errInvalid("devices.endpoints: the client group %s/%s uses the host of endpoint %q as proof of its trusted network %q; devices reach an endpoint from every network, so change the trusted network first",
				group.Namespace, group.Name, id, n.Name)
		}
	})
	if err != nil {
		return err
	}
	return refusal
}

// checkStoredNetworks is checkEndpointNetworks against the store of the node.
func (s *Server) checkStoredNetworks(ctx context.Context, next *config.Config) error {
	return checkEndpointNetworks(next, func(visit func(store.Object)) error {
		return s.listAll(ctx, "ClientGroup", "", visit)
	})
}

// changesEndpoints reports whether a settings change touches devices.endpoints.
func changesEndpoints(paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool { return p == "devices.endpoints" || strings.HasPrefix(p, "devices.endpoints.") })
}

// commandTrustedNetworks is checkTrustedNetworks against the settings of the transaction.
func (s *Server) commandTrustedNetworks(ctx context.Context, tx *sqlite.CommandTx, prepared preparedCommandWrite) error {
	group, ok := prepared.result.obj.(*public.ClientGroup)
	if !ok || prepared.result.result == ResultUnchanged || group.Spec.Devices == nil || len(group.Spec.Devices.TrustedNetworks) == 0 {
		return nil
	}
	_, _, cfg, err := currentSettings(ctx, tx, s.opts.Config)
	if errors.Is(err, store.ErrNotFound) {
		cfg, err = s.opts.Config, nil // before the first settings object
	}
	if err != nil {
		return err
	}
	return checkTrustedNetworks(cfg, group)
}
