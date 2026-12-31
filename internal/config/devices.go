package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	devicekinds "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Devices are the cluster settings of managed devices
// (dev-docs/device-agent.md 8.3). The settings of one group of devices are
// ClientGroup.spec.devices. What belongs to a node is in
// Listeners.Devices, HTTPListener.Devices and Edge.Devices.
//
// The rules that need more than this section are methods of Config:
// DeviceEndpoints, DeviceLogging and DeviceDashboardURL.
type Devices struct {
	// Enabled turns the feature on: the devices listener runs, credentials are
	// verified and the agent API answers. It follows a change without a restart.
	Enabled bool `koanf:"enabled" json:"enabled"`
	// Instance is the identity every device stores at its enrollment. Empty means
	// the cluster ID of the store, which changes with the store, so the dialog
	// saves the present one here. The caller resolves the empty value; this package
	// does not know the store.
	Instance string `koanf:"instance" json:"instance"`
	// Endpoints are the ways to this server, at most deviceproto.MaxEndpoints, in
	// the order to try. Use Config.DeviceEndpoints, which fills in what is left out.
	Endpoints []DeviceEndpoint `koanf:"endpoints" json:"endpoints"`
	// DefaultGroup is the ClientGroup, as namespace/name, of a token, profile or
	// browser enrollment that names none.
	DefaultGroup string `koanf:"defaultGroup" json:"defaultGroup"`
	// CredentialMaxAge is the age at which a credential is replaced; 0 never.
	CredentialMaxAge Duration `koanf:"credentialMaxAge" json:"credentialMaxAge"`
	// RecordAddress keeps the network address of a device in its status and, as far
	// as querylog.privacy allows, in the query log.
	RecordAddress bool             `koanf:"recordAddress" json:"recordAddress"`
	RateLimit     DeviceRateLimit  `koanf:"rateLimit" json:"rateLimit"`
	Enrollment    DeviceEnrollment `koanf:"enrollment" json:"enrollment"`
}

// DeviceEndpoint is one entry of devices.endpoints as configured. The empty
// fields have a meaning; Config.DeviceEndpoints resolves it.
type DeviceEndpoint struct {
	ID  string `koanf:"id" json:"id"`
	DNS string `koanf:"dns" json:"dns"`
	// API is the agent API; empty: the same origin as DNS.
	API string `koanf:"api" json:"api,omitempty"`
	// Addresses are fixed IP addresses for the host name of DNS and API.
	Addresses []string `koanf:"addresses" json:"addresses,omitempty"`
	// Trust is DeviceTrustAuto (also when empty), pin or webpki.
	Trust string `koanf:"trust" json:"trust,omitempty"`
	Scope string `koanf:"scope" json:"scope"`
}

// DeviceRateLimit bounds the queries of one verified device. 0 removes the limit.
type DeviceRateLimit struct {
	QPS   int `koanf:"qps" json:"qps"`
	Burst int `koanf:"burst" json:"burst"`
}

// DeviceEnrollment configures enrollment without a token: the person signs in at
// the dashboard and confirms a code.
type DeviceEnrollment struct {
	Browser bool `koanf:"browser" json:"browser"`
	// DashboardURL is the address the agent opens; empty: blockPage.dashboardURL.
	DashboardURL string `koanf:"dashboardURL" json:"dashboardURL"`
	// Group is the ClientGroup, as namespace/name; empty: devices.defaultGroup.
	Group           string `koanf:"group" json:"group"`
	RequireApproval bool   `koanf:"requireApproval" json:"requireApproval"`
}

// DevicesListener is the listener that serves managed devices only: DNS over
// HTTPS at deviceproto.DNSPath and the agent API at deviceproto.BasePath
// (dev-docs/device-agent.md 7.1). It runs while Devices.Enabled is true and
// Address is not empty.
type DevicesListener struct {
	Address string `koanf:"address" json:"address"`
	// HTTP3 serves the same over QUIC on the UDP port of the same number.
	HTTP3 bool `koanf:"http3" json:"http3"`
	// TLS replaces the derived certificate (internal/devicetls) with the owner's
	// own; pins then do not apply.
	TLS TLSFiles `koanf:"tls" json:"tls"`
}

// DeviceTrustAuto is the default of DeviceEndpoint.Trust.
const DeviceTrustAuto = "auto"

// Values of HTTPListener.Devices and Edge.Devices: whether queries with a device
// credential are served there.
const (
	// DevicesOff treats a credential like any other unknown header or path.
	DevicesOff = "off"
	// DevicesAllow verifies a credential and serves everybody else as before.
	DevicesAllow = "allow"
	// DevicesOnly refuses a query without a valid credential.
	DevicesOnly = "only"
)

// DeviceActivationPath is the dashboard page on which a person confirms the code
// of a browser enrollment.
const DeviceActivationPath = "/devices/activate"

// minCredentialMaxAge is the shortest devices.credentialMaxAge besides 0. The old
// credential stays valid for a day after a rotation.
const minCredentialMaxAge = Duration(24 * time.Hour)

// EnrollmentGroup returns the ClientGroup, as namespace/name, of a browser
// enrollment.
func (d Devices) EnrollmentGroup() string {
	if d.Enrollment.Group != "" {
		return d.Enrollment.Group
	}
	return d.DefaultGroup
}

// DeviceEndpoints returns devices.endpoints as they go on the wire: api filled in,
// auto resolved, addresses never nil (dev-docs/device-agent.md 7.3). All nodes with
// equal settings get the same list; it is part of the config tag.
//
// auto is pin when the entry has no api of another origin and this node's devices
// listener runs with its derived certificate, and webpki otherwise. http3 is true
// for an endpoint that the devices listener itself serves while
// listeners.devices.http3 is on; an endpoint marked webpki by hand belongs to
// something in front of kudurru, which this configuration does not describe.
func (c *Config) DeviceEndpoints() []deviceproto.Endpoint {
	l := c.Listeners.Devices
	out := make([]deviceproto.Endpoint, 0, len(c.Devices.Endpoints))
	for _, e := range c.Devices.Endpoints {
		api := e.API
		if api == "" {
			api = deviceproto.DefaultAPI(e.DNS)
		} else {
			api = strings.TrimSuffix(api, "/")
			if u, err := url.Parse(api); err == nil && u.Path == "" {
				api += deviceproto.BasePath
			}
		}
		own := l.Address != "" && deviceproto.SameOrigin(e.DNS, api)
		trust := deviceproto.Trust(e.Trust)
		if e.Trust == "" || e.Trust == DeviceTrustAuto {
			trust = deviceproto.TrustWebPKI
			if own && l.TLS.CertFile == "" {
				trust = deviceproto.TrustPin
			}
		} else {
			own = own && trust == deviceproto.TrustPin
		}
		addresses := make([]string, 0, len(e.Addresses))
		for _, a := range e.Addresses {
			if ip, err := netip.ParseAddr(a); err == nil {
				a = ip.Unmap().String()
			}
			addresses = append(addresses, a)
		}
		out = append(out, deviceproto.Endpoint{
			ID: e.ID, DNS: e.DNS, API: api, Addresses: addresses, Trust: trust,
			Scope: deviceproto.Scope(e.Scope), HTTP3: own && l.HTTP3,
		})
	}
	return out
}

// DeviceLogging is what the agent tells the user of a device about the query log
// (dev-docs/device-agent.md 5.9.3). It describes what is stored, not what the
// privacy setting asks for: a raw dnstap sink receives whole messages whatever that
// setting says, so its presence makes the mode full.
//
// Address is devices.recordAddress in every mode, off included: the status of a
// device keeps its last network address while that key is on, whatever the query
// log does (9.2). With the key off no address is stored anywhere, because the query
// log then leaves the address of a device out too, raw sinks included. Notice is
// empty; it is the text of the client group (devicekinds AgentPolicy).
func (c *Config) DeviceLogging() deviceproto.Logging {
	l := deviceproto.Logging{Mode: deviceproto.LogOff, Address: c.Devices.RecordAddress}
	if c.Querylog.Enabled {
		l.Mode = deviceproto.LogMode(c.Querylog.Privacy)
		if len(RawQuerylogSinks(c.Querylog)) > 0 {
			l.Mode = deviceproto.LogFull
		}
	}
	return l
}

// DeviceDashboardURL is the dashboard address of browser enrollment without a
// slash at its end: devices.enrollment.dashboardURL, else blockPage.dashboardURL,
// else empty.
func (c *Config) DeviceDashboardURL() string {
	u := c.Devices.Enrollment.DashboardURL
	if u == "" {
		u = c.BlockPage.DashboardURL
	}
	return strings.TrimSuffix(u, "/")
}

// DeviceActivationURL is the page that the agent opens for a browser enrollment,
// and empty without a dashboard address. It never holds the code.
func (c *Config) DeviceActivationURL() string {
	if u := c.DeviceDashboardURL(); u != "" {
		return u + DeviceActivationPath
	}
	return ""
}

// validateDevices checks the rules of dev-docs/device-agent.md 8.3 that the
// metadata cannot express. The rules that compare with other listeners apply only
// while devices are on: the default address of the devices listener must not make an
// existing configuration invalid.
func (c *Config) validateDevices() []error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	d, l := c.Devices, c.Listeners.Devices

	if d.Instance != "" && !deviceproto.ValidInstance(d.Instance) {
		fail("devices.instance: use 8 to 64 letters, digits and hyphens")
	}
	if d.CredentialMaxAge != 0 && d.CredentialMaxAge < minCredentialMaxAge {
		fail("devices.credentialMaxAge: %s is shorter than %s (use 0 to never replace credentials)", d.CredentialMaxAge, minCredentialMaxAge)
	}
	// An empty default group is refused, unlike the empty enrollment group.
	if !devicekinds.ValidGroup(d.DefaultGroup) {
		fail("devices.defaultGroup: %q is not namespace/name, e.g. default/default", d.DefaultGroup)
	}
	if g := d.Enrollment.Group; g != "" && !devicekinds.ValidGroup(g) {
		fail("devices.enrollment.group: %q is not namespace/name, e.g. default/default", g)
	}
	if (l.TLS.CertFile == "") != (l.TLS.KeyFile == "") {
		fail("listeners.devices.tls: certFile and keyFile must be set together")
	}
	if l.HTTP3 && l.Address == "" {
		fail("listeners.devices.http3: needs listeners.devices.address")
	}
	errs = append(errs, c.validateDeviceEndpoints()...)
	errs = append(errs, c.validateDeviceDashboard()...)
	if !d.Enabled {
		return errs
	}
	if c.Cluster.Static() && d.Instance == "" {
		fail("devices.instance: required with cluster.role static, because every node has a store of its own; set the same value on every node")
	}
	return append(errs, c.validateDeviceAddress()...)
}

func (c *Config) validateDeviceEndpoints() []error {
	var errs []error
	list := c.Devices.Endpoints
	if len(list) > deviceproto.MaxEndpoints {
		errs = append(errs, fmt.Errorf("devices.endpoints: %d entries, at most %d are supported", len(list), deviceproto.MaxEndpoints))
	}
	resolved := c.DeviceEndpoints()
	seen := make(map[string]bool, len(list))
	for i, e := range list {
		at := fmt.Sprintf("devices.endpoints[%d]", i)
		if e.ID != "" { // The shape reports a missing one.
			if !deviceproto.ValidEndpointID(e.ID) {
				errs = append(errs, fmt.Errorf("%s.id: %q is not a label of at most 32 lower-case letters, digits and hyphens", at, e.ID))
			}
			if seen[e.ID] {
				errs = append(errs, fmt.Errorf("%s.id: %q is used twice", at, e.ID))
			}
			seen[e.ID] = true
		}
		if e.DNS == "" {
			continue
		}
		if err := deviceproto.CheckURL(e.DNS); err != nil {
			errs = append(errs, fmt.Errorf("%s.dns: %w", at, err))
			continue
		}
		if u, err := url.Parse(e.DNS); err == nil && strings.Trim(u.Path, "/") == "" {
			errs = append(errs, fmt.Errorf("%s.dns: the path is missing, usually %s", at, deviceproto.DNSPath))
		}
		if e.API != "" {
			if err := deviceproto.CheckURL(e.API); err != nil {
				errs = append(errs, fmt.Errorf("%s.api: %w", at, err))
				continue
			}
			if !strings.HasSuffix(resolved[i].API, deviceproto.BasePath) {
				errs = append(errs, fmt.Errorf("%s.api: the path must end in %s, or be left out", at, deviceproto.BasePath))
			}
		}
		if len(e.Addresses) > deviceproto.MaxEndpointAddress {
			errs = append(errs, fmt.Errorf("%s.addresses: at most %d", at, deviceproto.MaxEndpointAddress))
		}
		if resolved[i].Trust != deviceproto.TrustPin {
			continue
		}
		switch {
		case c.Listeners.Devices.TLS.CertFile != "":
			errs = append(errs, fmt.Errorf("%s.trust: pin works only with the certificate kudurru makes itself; remove listeners.devices.tls or use webpki", at))
		case !deviceproto.SameOrigin(e.DNS, resolved[i].API):
			errs = append(errs, fmt.Errorf("%s.trust: pin needs dns and api at the devices listener; an api on another host or port needs webpki", at))
		case c.edgeServes(e.DNS):
			errs = append(errs, fmt.Errorf("%s.trust: this address is the dnsdist edge, which has a certificate of its own; set trust: webpki and an api address", at))
		}
	}
	return errs
}

// edgeServes reports whether an endpoint URL is certainly the DoH or DoH3 address
// of the edge configured on this host. An edge bound to every address, or a name,
// proves nothing; the setup check finds that case (dev-docs/device-agent.md 8.2).
func (c *Config) edgeServes(dnsURL string) bool {
	if c.Edge.Devices == "" || c.Edge.Devices == DevicesOff {
		return false
	}
	u, err := url.Parse(dnsURL)
	if err != nil {
		return false
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	host, err := netip.ParseAddr(u.Hostname())
	if err != nil {
		return false
	}
	for _, bind := range []string{c.Edge.DoH, c.Edge.DoH3} {
		_, bindPort, err := net.SplitHostPort(bind)
		if err != nil || bindPort != port {
			continue
		}
		if ip, ok := specificHost(bind); ok && ip == host.Unmap() {
			return true
		}
	}
	return false
}

func (c *Config) validateDeviceDashboard() []error {
	e := c.Devices.Enrollment
	key, u := "devices.enrollment.dashboardURL", e.DashboardURL
	if u == "" {
		if !e.Browser {
			return nil
		}
		key, u = "blockPage.dashboardURL", c.BlockPage.DashboardURL
	}
	if u == "" {
		return []error{errors.New("devices.enrollment.browser: needs the address of the dashboard; set devices.enrollment.dashboardURL or blockPage.dashboardURL")}
	}
	if err := deviceproto.CheckURL(u); err != nil {
		if key == "blockPage.dashboardURL" {
			return []error{fmt.Errorf("devices.enrollment.browser: blockPage.dashboardURL cannot be used (%w); set devices.enrollment.dashboardURL", err)}
		}
		return []error{fmt.Errorf("%s: %w", key, err)}
	}
	return nil
}

// validateDeviceAddress refuses an address that another listener of this node
// already has: the devices listener would fail to bind at every attempt.
func (c *Config) validateDeviceAddress() []error {
	l := c.Listeners
	if l.Devices.Address == "" {
		return nil
	}
	type bind struct{ key, address string }
	var tcp, udp []bind
	add := func(list *[]bind, key, address string) {
		if address != "" {
			*list = append(*list, bind{key, address})
		}
	}
	for i, x := range l.DNS {
		all := len(x.Protocols) == 0
		for _, p := range x.Protocols {
			all = all || strings.EqualFold(p, "tcp")
		}
		if all {
			add(&tcp, fmt.Sprintf("listeners.dns[%d].address", i), x.Address)
		}
	}
	for i, x := range l.DoT {
		add(&tcp, fmt.Sprintf("listeners.dot[%d].address", i), x.Address)
	}
	for i, x := range l.DoH {
		add(&tcp, fmt.Sprintf("listeners.doh[%d].address", i), x.Address)
	}
	for i, x := range l.Dnstap {
		if _, address, ok := strings.Cut(x.Address, ":"); ok && !strings.HasPrefix(x.Address, "unix:") {
			add(&tcp, fmt.Sprintf("listeners.dnstap[%d].address", i), address)
		}
	}
	add(&tcp, "listeners.api.address", l.API.Address)
	add(&tcp, "listeners.ops.address", l.Ops.Address)
	add(&tcp, "listeners.metrics.address", l.Metrics.Address)
	add(&tcp, "listeners.internal.address", l.Internal.Address)
	if c.BlockPage.Enabled {
		add(&tcp, "listeners.blockPage.http", l.BlockPage.HTTP)
		add(&tcp, "listeners.blockPage.https", l.BlockPage.HTTPS)
	}
	if c.ExternalDNS.Webhook.Enabled {
		add(&tcp, "externalDNS.webhook.listen", c.ExternalDNS.Webhook.Listen)
	}
	if l.Devices.HTTP3 {
		for i, x := range l.DNS {
			all := len(x.Protocols) == 0
			for _, p := range x.Protocols {
				all = all || strings.EqualFold(p, "udp")
			}
			if all {
				add(&udp, fmt.Sprintf("listeners.dns[%d].address", i), x.Address)
			}
		}
		for i, x := range l.DoQ {
			add(&udp, fmt.Sprintf("listeners.doq[%d].address", i), x.Address)
		}
		for i, x := range l.DoH3 {
			add(&udp, fmt.Sprintf("listeners.doh3[%d].address", i), x.Address)
		}
	}
	var errs []error
	for _, b := range append(tcp, udp...) {
		if sameBind(l.Devices.Address, b.address) {
			errs = append(errs, fmt.Errorf("listeners.devices.address: %s is already used by %s (%s); choose another port", l.Devices.Address, b.key, b.address))
		}
	}
	return errs
}

// sameBind reports whether two host:port addresses cannot be bound at the same
// time: the same port, and the same host or one that means every address. Port 0
// takes any free port.
func sameBind(a, b string) bool {
	hostA, portA, errA := net.SplitHostPort(a)
	hostB, portB, errB := net.SplitHostPort(b)
	if errA != nil || errB != nil || portA != portB || portA == "0" {
		return false
	}
	every := func(host string) (v4, v6 bool) {
		switch ip, err := netip.ParseAddr(host); {
		case host == "":
			return true, true
		case err != nil || !ip.IsUnspecified():
			return false, false
		case ip.Is4():
			return true, false
		default: // Go binds [::] for both families.
			return true, true
		}
	}
	covers := func(wide, host string) bool {
		v4, v6 := every(wide)
		ip, err := netip.ParseAddr(host)
		if host == "" || err != nil {
			return v4 || v6
		}
		if ip.IsUnspecified() {
			return v4
		}
		if ip.Unmap().Is4() {
			return v4
		}
		return v6
	}
	return strings.EqualFold(hostA, hostB) || covers(hostA, hostB) || covers(hostB, hostA)
}
