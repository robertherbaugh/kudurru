package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

func TestDevicesDefaults(t *testing.T) {
	cfg, err := Load("", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Devices{
		Endpoints: []DeviceEndpoint{}, DefaultGroup: "default/default", RecordAddress: true,
		RateLimit: DeviceRateLimit{QPS: 100, Burst: 1000}, Enrollment: DeviceEnrollment{RequireApproval: true},
	}
	if !reflect.DeepEqual(cfg.Devices, want) {
		t.Errorf("devices defaults: %+v", cfg.Devices)
	}
	if l := cfg.Listeners.Devices; l.Address != "0.0.0.0:8443" || l.HTTP3 || l.TLS != (TLSFiles{}) {
		t.Errorf("listeners.devices defaults: %+v", l)
	}
	if cfg.Edge.Devices != DevicesOff {
		t.Errorf("edge.devices default: %q", cfg.Edge.Devices)
	}
	if got := cfg.DeviceEndpoints(); got == nil || len(got) != 0 {
		t.Errorf("endpoints of an empty list: %#v", got)
	}
	if u := cfg.DeviceActivationURL(); u != "" {
		t.Errorf("activation URL without a dashboard: %q", u)
	}
	// A listener on the default port keeps working after an upgrade: the
	// collision counts only when devices are on.
	if _, err := loadYAML(t, "listeners: {api: {address: ':8443'}}\n"); err != nil {
		t.Errorf("devices are off: %v", err)
	}
}

const deviceEndpointsDoc = `devices:
  enabled: true
  endpoints:
    - {id: home, dns: 'https://192.168.1.10:8443/dns-query', scope: lan}
    - {id: away, dns: 'https://DNS.home.example:8443/dns-query', scope: public, addresses: ['::ffff:203.0.113.7', '2001:DB8::1']}
    - {id: proxy, dns: 'https://dns.example.com/dns-query', trust: webpki, scope: public}
    - {id: edge, dns: 'https://edge.example.com/dns-query', api: 'https://api.example.com', scope: public}
    - {id: port, dns: 'https://h.example/dns-query', api: 'https://h.example:443/kudurru-agent/v1/', trust: auto, scope: public}
`

func TestDeviceEndpoints(t *testing.T) {
	type row struct {
		id, api   string
		trust     deviceproto.Trust
		http3     bool
		addresses []string
	}
	const (
		home  = "https://192.168.1.10:8443/kudurru-agent/v1"
		away  = "https://DNS.home.example:8443/kudurru-agent/v1"
		proxy = "https://dns.example.com/kudurru-agent/v1"
		edge  = "https://api.example.com/kudurru-agent/v1"
		port  = "https://h.example:443/kudurru-agent/v1"
	)
	addresses := []string{"203.0.113.7", "2001:db8::1"}
	for _, tc := range []struct {
		name, listener string
		want           []row
	}{
		{"derived certificate", "{}", []row{
			{"home", home, deviceproto.TrustPin, false, nil}, {"away", away, deviceproto.TrustPin, false, addresses},
			{"proxy", proxy, deviceproto.TrustWebPKI, false, nil}, {"edge", edge, deviceproto.TrustWebPKI, false, nil}, {"port", port, deviceproto.TrustPin, false, nil},
		}},
		{"http3", "{http3: true}", []row{
			{"home", home, deviceproto.TrustPin, true, nil}, {"away", away, deviceproto.TrustPin, true, addresses},
			{"proxy", proxy, deviceproto.TrustWebPKI, false, nil}, {"edge", edge, deviceproto.TrustWebPKI, false, nil}, {"port", port, deviceproto.TrustPin, true, nil},
		}},
		{"own certificate", "{http3: true, tls: {certFile: /c.pem, keyFile: /k.pem}}", []row{
			{"home", home, deviceproto.TrustWebPKI, true, nil}, {"away", away, deviceproto.TrustWebPKI, true, addresses},
			{"proxy", proxy, deviceproto.TrustWebPKI, false, nil}, {"edge", edge, deviceproto.TrustWebPKI, false, nil}, {"port", port, deviceproto.TrustWebPKI, true, nil},
		}},
		{"no listener on this node", "{address: ''}", []row{
			{"home", home, deviceproto.TrustWebPKI, false, nil}, {"away", away, deviceproto.TrustWebPKI, false, addresses},
			{"proxy", proxy, deviceproto.TrustWebPKI, false, nil}, {"edge", edge, deviceproto.TrustWebPKI, false, nil}, {"port", port, deviceproto.TrustWebPKI, false, nil},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadYAML(t, deviceEndpointsDoc+"listeners: {devices: "+tc.listener+"}\n")
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.DeviceEndpoints()
			if len(got) != len(tc.want) {
				t.Fatalf("%d endpoints", len(got))
			}
			for i, w := range tc.want {
				g := got[i]
				if w.addresses == nil {
					w.addresses = []string{}
				}
				if g.ID != w.id || g.API != w.api || g.Trust != w.trust || g.HTTP3 != w.http3 || !reflect.DeepEqual(g.Addresses, w.addresses) {
					t.Errorf("%s = %+v, want %+v", w.id, g, w)
				}
				if err := g.Validate(); err != nil {
					t.Errorf("%s does not pass the check of the agent: %v", w.id, err)
				}
			}
		})
	}
}

// A settings document that goes through the API and back keeps the entries, and an
// empty optional field does not appear: the Kudurru CRD knows no empty trust.
func TestDeviceSettingsRoundTrip(t *testing.T) {
	cfg, err := loadYAML(t, deviceEndpointsDoc)
	if err != nil {
		t.Fatal(err)
	}
	next, err := FromFlat(Flatten(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(next.Devices, cfg.Devices) {
		t.Errorf("round trip: %+v, want %+v", next.Devices, cfg.Devices)
	}
	raw, err := json.Marshal(cfg.Devices.Endpoints[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"home","dns":"https://192.168.1.10:8443/dns-query","scope":"lan"}`; string(raw) != want {
		t.Errorf("entry = %s, want %s", raw, want)
	}
}

func TestDeviceLogging(t *testing.T) {
	const raw = "sinks: [{name: c, type: dnstap, dnstap: {target: 'tcp:127.0.0.1:6000', raw: true}}]"
	for _, tc := range []struct {
		querylog, devices string
		mode              deviceproto.LogMode
		address           bool
	}{
		{"{}", "{}", deviceproto.LogFull, true},
		{"{}", "{recordAddress: false}", deviceproto.LogFull, false},
		// The status of a device keeps its address whatever the query log does.
		{"{enabled: false}", "{}", deviceproto.LogOff, true},
		{"{enabled: false}", "{recordAddress: false}", deviceproto.LogOff, false},
		{"{privacy: anonymize_client}", "{}", deviceproto.LogAnonymizeClient, true},
		{"{privacy: hide_domains}", "{}", deviceproto.LogHideDomains, true},
		{"{privacy: hide_domains_clients}", "{}", deviceproto.LogHideDomainsClients, true},
		{"{privacy: nothing}", "{}", deviceproto.LogNothing, true},
		{"{privacy: nothing}", "{recordAddress: false}", deviceproto.LogNothing, false},
		{"{privacy: nothing, " + raw + "}", "{}", deviceproto.LogFull, true},
		{"{privacy: nothing, " + raw + "}", "{recordAddress: false}", deviceproto.LogFull, false},
		{"{enabled: false, " + raw + "}", "{}", deviceproto.LogOff, true},
	} {
		cfg, err := loadYAML(t, "querylog: "+tc.querylog+"\ndevices: "+tc.devices+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := cfg.DeviceLogging(), (deviceproto.Logging{Mode: tc.mode, Address: tc.address}); got != want {
			t.Errorf("querylog %s, devices %s: %+v, want %+v", tc.querylog, tc.devices, got, want)
		}
	}
}

func TestDeviceDashboardURL(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{"blockPage: {dashboardURL: 'http://192.168.1.10:8080'}\n", "http://192.168.1.10:8080/devices/activate"},
		{"blockPage: {dashboardURL: 'https://a.example'}\ndevices: {enrollment: {browser: true}}\n", "https://a.example/devices/activate"},
		{"blockPage: {dashboardURL: 'http://a.example'}\ndevices: {enrollment: {browser: true, dashboardURL: 'https://b.example/kudurru/', group: lab/staff}}\n", "https://b.example/kudurru/devices/activate"},
	} {
		cfg, err := loadYAML(t, tc.doc)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.DeviceActivationURL(); got != tc.want {
			t.Errorf("activation URL = %q, want %q", got, tc.want)
		}
	}
	if g := (Devices{DefaultGroup: "a/b"}).EnrollmentGroup(); g != "a/b" {
		t.Errorf("enrollment group = %q", g)
	}
	if g := (Devices{DefaultGroup: "a/b", Enrollment: DeviceEnrollment{Group: "c/d"}}).EnrollmentGroup(); g != "c/d" {
		t.Errorf("enrollment group = %q", g)
	}
}

func TestDevicesValidation(t *testing.T) {
	const home = "{id: home, dns: 'https://192.168.1.10:8443/dns-query', scope: lan}"
	endpoint := func(fields string) string { return "devices: {endpoints: [{" + fields + "}]}\n" }
	for _, tc := range []struct{ name, doc, want string }{
		{"instance", "devices: {instance: 'a b'}\n", "devices.instance: use 8 to 64"},
		{"max age", "devices: {credentialMaxAge: 1h}\n", "devices.credentialMaxAge: 1h0m0s is shorter than 24h0m0s"},
		{"negative max age", "devices: {credentialMaxAge: -48h}\n", "devices.credentialMaxAge"},
		{"default group", "devices: {defaultGroup: laptops}\n", `devices.defaultGroup: "laptops" is not namespace/name`},
		{"no default group", "devices: {defaultGroup: ''}\n", "devices.defaultGroup"},
		{"enrollment group", "devices: {enrollment: {group: a/b/c}}\n", "devices.enrollment.group"},
		{"rate", "devices: {rateLimit: {qps: -1}}\n", "devices.rateLimit.qps: -1 is outside"},
		{"half a key pair", "listeners: {devices: {tls: {certFile: /x.crt}}}\n", "listeners.devices.tls: certFile and keyFile must be set together"},
		{"http3 without an address", "listeners: {devices: {address: '', http3: true}}\n", "listeners.devices.http3: needs"},
		{"listener syntax", "listeners: {devices: {address: '8443'}}\n", "is not host:port"},
		{"doh mode", "listeners: {doh: [{address: ':443', tls: {certFile: /c, keyFile: /k}, devices: sometimes}]}\n", `listeners.doh[0].devices: unknown value "sometimes" (off, allow, only)`},
		{"edge mode", "edge: {devices: yes please}\n", "edge.devices: unknown value"},

		{"no id", endpoint("dns: 'https://a.example/dns-query', scope: lan"), "devices.endpoints[0].id"},
		{"no dns", endpoint("id: a, scope: lan"), "devices.endpoints[0].dns"},
		{"no scope", endpoint("id: a, dns: 'https://a.example/dns-query'"), "devices.endpoints[0].scope"},
		{"scope", endpoint("id: a, dns: 'https://a.example/dns-query', scope: moon"), "devices.endpoints[0].scope: unknown value"},
		{"trust", endpoint("id: a, dns: 'https://a.example/dns-query', scope: lan, trust: hope"), "devices.endpoints[0].trust: unknown value"},
		{"id", endpoint("id: 'A b', dns: 'https://a.example/dns-query', scope: lan"), "devices.endpoints[0].id"},
		{"http", endpoint("id: a, dns: 'http://a.example/dns-query', scope: lan"), "devices.endpoints[0].dns: the URL must start with https://"},
		{"user name", endpoint("id: a, dns: 'https://u@a.example/dns-query', scope: lan"), "devices.endpoints[0].dns: the URL must not hold a user name"},
		{"query", endpoint("id: a, dns: 'https://a.example/dns-query?x=1', scope: lan"), "devices.endpoints[0].dns: the URL must not hold a query"},
		{"no path", endpoint("id: a, dns: 'https://a.example/', scope: lan"), "devices.endpoints[0].dns: the path is missing"},
		{"api http", endpoint("id: a, dns: 'https://a.example/dns-query', api: 'http://b.example', scope: lan"), "devices.endpoints[0].api: the URL must start with https://"},
		{"api path", endpoint("id: a, dns: 'https://a.example/dns-query', api: 'https://b.example/x', scope: lan"), "devices.endpoints[0].api: the path must end in /kudurru-agent/v1"},
		{"address", endpoint("id: a, dns: 'https://a.example/dns-query', scope: lan, addresses: [router]"), "devices.endpoints[0].addresses[0]"},
		{"addresses", endpoint("id: a, dns: 'https://a.example/dns-query', scope: lan, addresses: [" + strings.Repeat("192.0.2.1, ", 9) + "]"), "devices.endpoints[0].addresses: at most 8"},
		{"twice", "devices: {endpoints: [" + home + ", " + home + "]}\n", `devices.endpoints[1].id: "home" is used twice`},
		{"too many", "devices: {endpoints: [" + strings.Repeat(home+", ", 9) + "]}\n", "9 entries, at most 8"},
		{"pin with an own certificate", endpoint("id: a, dns: 'https://a.example/dns-query', scope: lan, trust: pin") + "listeners: {devices: {tls: {certFile: /c, keyFile: /k}}}\n", "devices.endpoints[0].trust: pin works only with the certificate kudurru makes itself"},
		{"pin with another api", endpoint("id: a, dns: 'https://a.example/dns-query', api: 'https://b.example', scope: lan, trust: pin"), "devices.endpoints[0].trust: pin needs dns and api at the devices listener"},
		{"pin at the edge", endpoint("id: a, dns: 'https://192.0.2.5/dns-query', scope: lan, trust: pin") + "edge: {doh: '192.0.2.5:443', devices: allow}\n", "devices.endpoints[0].trust: this address is the dnsdist edge"},
		{"auto at the edge", endpoint("id: a, dns: 'https://192.0.2.5/dns-query', scope: lan") + "edge: {doh3: '192.0.2.5:443', devices: only}\n", "devices.endpoints[0].trust: this address is the dnsdist edge"},

		{"browser without a dashboard", "devices: {enrollment: {browser: true}}\n", "devices.enrollment.browser: needs the address of the dashboard"},
		{"browser with an http dashboard", "devices: {enrollment: {browser: true}}\nblockPage: {dashboardURL: 'http://192.168.1.10:8080'}\n", "devices.enrollment.browser: blockPage.dashboardURL cannot be used"},
		{"dashboard", "devices: {enrollment: {dashboardURL: 'http://a.example'}}\n", "devices.enrollment.dashboardURL: the URL must start with https://"},

		{"api listener", "devices: {enabled: true}\nlisteners: {api: {address: ':8443'}}\n", "listeners.devices.address: 0.0.0.0:8443 is already used by listeners.api.address (:8443)"},
		{"doh listener", "devices: {enabled: true}\nlisteners: {doh: [{address: '192.0.2.1:8443', tls: {certFile: /c, keyFile: /k}}]}\n", "already used by listeners.doh[0].address"},
		{"block page", "devices: {enabled: true}\nblockPage: {enabled: true, ipv4: 192.0.2.1}\nlisteners: {blockPage: {https: ':8443'}}\n", "already used by listeners.blockPage.https"},
		{"dnstap", "devices: {enabled: true}\nlisteners: {dnstap: [{address: 'tcp:127.0.0.1:8443', from: [127.0.0.1/32]}]}\n", "already used by listeners.dnstap[0].address"},
		{"http3 port", "devices: {enabled: true}\nlisteners: {devices: {http3: true}, doh3: [{address: ':8443', tls: {certFile: /c, keyFile: /k}}]}\n", "already used by listeners.doh3[0].address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.doc)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
	for _, tc := range []struct{ name, doc string }{
		{"doh3 beside a tcp devices listener", "devices: {enabled: true}\nlisteners: {doh3: [{address: ':8443', tls: {certFile: /c, keyFile: /k}, devices: only}]}\n"},
		{"same port, other address", "devices: {enabled: true}\nlisteners: {devices: {address: '192.0.2.1:8443'}, api: {address: '192.0.2.2:8443'}}\n"},
		{"block page is off", "devices: {enabled: true}\nlisteners: {blockPage: {https: ':8443'}}\n"},
		{"no listener on this node", "devices: {enabled: true}\nlisteners: {devices: {address: ''}, api: {address: ':8443'}}\n"},
		{"webpki at the edge", endpoint("id: a, dns: 'https://192.0.2.5/dns-query', api: 'https://192.0.2.5:8080', trust: webpki, scope: lan") + "edge: {doh: '192.0.2.5:443', devices: allow}\n"},
		{"edge without devices", endpoint("id: a, dns: 'https://192.0.2.5/dns-query', scope: lan") + "edge: {doh: '192.0.2.5:443'}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadYAML(t, tc.doc); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestStaticDevicesNeedAnInstance(t *testing.T) {
	doc := `cluster: {role: static, peers: [{name: a, address: '192.0.2.1:8082'}]}
node: {name: a}
devices: {enabled: true}
`
	if _, err := loadYAML(t, doc); err == nil || !strings.Contains(err.Error(), "devices.instance: required with cluster.role static") {
		t.Errorf("error = %v", err)
	}
	if _, err := loadYAML(t, strings.Replace(doc, "enabled: true", "enabled: true, instance: home-1234", 1)); err != nil {
		t.Error(err)
	}
}

func TestSameBind(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{":1", ":1", true}, {":1", ":2", false}, {":0", ":0", false},
		{"0.0.0.0:1", "192.0.2.1:1", true}, {"0.0.0.0:1", "[2001:db8::1]:1", false}, {"0.0.0.0:1", "[::]:1", true},
		{"[::]:1", "192.0.2.1:1", true}, {"[::]:1", "[2001:db8::1]:1", true}, {"[::1]:1", "[::1]:1", true},
		{"192.0.2.1:1", "192.0.2.2:1", false}, {"0.0.0.0:1", "localhost:1", true}, {"Host:1", "host:1", true}, {"nonsense", ":1", false},
	} {
		if got := sameBind(tc.a, tc.b); got != tc.want {
			t.Errorf("sameBind(%q, %q) = %v", tc.a, tc.b, got)
		}
		if got := sameBind(tc.b, tc.a); got != tc.want {
			t.Errorf("sameBind(%q, %q) = %v", tc.b, tc.a, got)
		}
	}
}

// The devices keys of a node stay in its file: a settings document cannot open a
// listener or replace a certificate.
func TestDeviceListenerIsHostOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte("listeners: {devices: {address: ':9'}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("", []string{"KUDURRU_SETTINGS_FILE=" + path}); err == nil || !strings.Contains(err.Error(), "listeners.devices.address is a node-scope key") {
		t.Errorf("error = %v", err)
	}
	for _, k := range Schema {
		node := strings.HasPrefix(k.Path, "listeners.devices.") || k.Path == "edge.devices"
		if node != (k.HostOnly && k.Scope == ScopeNode) && (node || strings.HasPrefix(k.Path, "devices.")) {
			t.Errorf("%s: hostOnly %v, scope %s", k.Path, k.HostOnly, k.Scope)
		}
	}
}
