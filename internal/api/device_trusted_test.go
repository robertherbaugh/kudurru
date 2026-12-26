package api

import (
	"net/http"
	"strings"
	"testing"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/store"
)

func endpointConfig(t *testing.T, cfg *config.Config) {
	t.Helper()
	cfg.Devices.Endpoints = []config.DeviceEndpoint{
		{ID: "home", DNS: "https://192.168.1.10:8443/dns-query", Scope: "lan"},
		{ID: "away", DNS: "https://dns.home.example/dns-query", API: "https://api.home.example/kudurru-agent/v1", Addresses: []string{"203.0.113.7", "2001:db8::7"}, Trust: "webpki", Scope: "public"},
	}
}

func trustedGroup(url string) map[string]any {
	return map[string]any{"kind": "ClientGroup", "metadata": map[string]any{"name": "office", "namespace": "default"}, "spec": map[string]any{
		"devices": map[string]any{"trustedNetworks": []any{map[string]any{"name": "Office", "url": url, "spki": "sha256/ZX9bW/aC4RkfWwf9CpQ6Jbh12SyHGhUxOGJRJLIyvdI="}}},
	}}
}

// TestTrustedNetworkIsNoEndpoint: a device uses the DNS of the network when the url of a
// trusted network presents its key. An endpoint of this server answers from every network,
// so it proves none (dev-docs/device-agent.md 11.6).
func TestTrustedNetworkIsNoEndpoint(t *testing.T) {
	refused := []string{
		"https://192.168.1.10/up", "https://192.168.1.10:8443/dns-query", "https://dns.home.example:9443/", "https://DNS.Home.Example./x",
		"https://api.home.example/canary", "https://203.0.113.7/", "https://[2001:db8::7]:8443/", "https://[2001:DB8:0::7]/", "https://[::ffff:203.0.113.7]/",
	}
	legacy := newHarness(t, func(o *Options) { endpointConfig(t, o.Config) })
	command, st := objectCommandHarness(t, nil)
	endpointConfig(t, command.srv.opts.Config)
	for name, h := range map[string]*harness{"store": legacy, "command": command} {
		t.Run(name, func(t *testing.T) {
			path := BasePath + "/objects/clientgroups/default/office"
			for _, u := range refused {
				r := h.do(http.MethodPut, path, "admin", trustedGroup(u)).want(http.StatusBadRequest)
				if r.errKey() != KeyInvalid || !strings.Contains(r.Body.String(), "Office") || !strings.Contains(r.Body.String(), "trustedNetworks") {
					t.Errorf("%s: %s", u, r.Body.String())
				}
			}
			h.do(http.MethodPut, path, "admin", trustedGroup("https://canary.corp.example/up")).want(http.StatusCreated)
			h.do(http.MethodPut, path, "admin", trustedGroup(refused[0])).want(http.StatusBadRequest)
			// A group that has no trusted network, or no settings for devices, is not looked at.
			h.do(http.MethodPut, BasePath+"/objects/clientgroups/default/kids", "admin", map[string]any{"kind": "ClientGroup",
				"metadata": map[string]any{"name": "kids", "namespace": "default"}, "spec": map[string]any{}}).want(http.StatusCreated)
		})
	}
	var stored public.ClientGroup
	if err := st.Get(t.Context(), store.Key{Kind: "ClientGroup", Namespace: "default", Name: "office"}, &stored); err != nil || stored.Spec.Devices.TrustedNetworks[0].URL != "https://canary.corp.example/up" {
		t.Errorf("stored %+v %v", stored.Spec.Devices, err)
	}
}

// TestEndpointIsNoTrustedNetwork is the same rule from the other side.
func TestEndpointIsNoTrustedNetwork(t *testing.T) {
	h := newHarness(t)
	h.do(http.MethodPut, BasePath+"/objects/clientgroups/default/office", "admin", trustedGroup("https://canary.corp.example/up")).want(http.StatusCreated)
	change := func(url string) map[string]any {
		return map[string]any{"devices": map[string]any{"endpoints": []any{map[string]any{"id": "away", "dns": url, "scope": "public"}}}}
	}
	r := h.do(http.MethodPatch, BasePath+"/settings", "admin", change("https://canary.corp.example:8443/dns-query")).want(http.StatusBadRequest)
	if r.errKey() != KeyInvalid || !strings.Contains(r.Body.String(), "default/office") {
		t.Errorf("answer %s", r.Body.String())
	}
	h.do(http.MethodPatch, BasePath+"/settings", "admin", change("https://dns.home.example:8443/dns-query")).want(http.StatusOK)
	h.do(http.MethodPatch, BasePath+"/settings", "admin", map[string]any{"cache": map[string]any{"maxEntries": 10}}).want(http.StatusOK)
}
