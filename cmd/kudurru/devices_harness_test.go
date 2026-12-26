package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
	"github.com/robertherbaugh/kudurru/internal/license"
)

// This file is a laptop and an administrator for the tests of managed devices. The laptop
// knows only what its enrollment link says: it recognizes the server by the pins, makes
// its own credential and resolves over DNS over HTTPS.

const (
	devicesZone     = "devices.test."
	devicesName     = "www." + devicesZone
	devicesAddress  = "192.0.2.80"
	devicesPassword = "mounted-test-password-1"
)

// devicesConfig is a mounted SQLite node with a devices listener and one zone in a file
// of its own. Devices are off, as on every node that was just installed.
func devicesConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, _ := mountedTestConfig(t)
	cfg.Auth.IdentityProviders = nil
	cfg.Listeners.Devices.Address = offlineFreeAddress(t, "tcp")
	cfg.Listeners.Internal.Address = offlineFreeAddress(t, "tcp")
	cfg.Listeners.Metrics.Address = offlineFreeAddress(t, "tcp")
	cfg.ObjectsDir = filepath.Join(t.TempDir(), "objects.d")
	if err := os.MkdirAll(cfg.ObjectsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.ObjectsDir, "zone.yaml"), []byte(devicesZoneFile), 0o600); err != nil {
		t.Fatal(err)
	}
	// A device is served from every network; a query without a credential only from here.
	cfg.Control.AllowedNetworks = []string{"127.0.0.0/8", "::1/128"}
	return cfg
}

const devicesZoneFile = `apiVersion: kudurru.io/v1alpha1
kind: DNSZone
metadata: {name: devices-test}
spec:
  zoneName: devices.test.
  type: primary
  soa: {mname: ns1.devices.test., rname: hostmaster.devices.test.}
---
apiVersion: kudurru.io/v1alpha1
kind: DNSRecordSet
metadata: {name: www-devices-test, namespace: default}
spec:
  zoneRef: {name: devices-test}
  endpoints:
    - {dnsName: www.devices.test, recordType: A, targets: ["192.0.2.80"], recordTTL: 60}
`

// deviceSeatsKey is a license of n devices.
func deviceSeatsKey(t *testing.T, n int) string {
	t.Helper()
	return trustTestKey(t)(license.Claims{Plan: license.PlanEnterprise, Nodes: 3, Devices: n, Features: []license.Feature{license.FeatureDevices, license.FeatureAudit}})
}

// deviceAdmin is a signed-in administrator of one node.
type deviceAdmin struct {
	t      *testing.T
	client *http.Client
	base   string // http://host:port/api/v1
	csrf   string
}

func newDeviceAdmin(t *testing.T, apiAddress, password string) *deviceAdmin {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &deviceAdmin{t: t, client: &http.Client{Jar: jar, Timeout: time.Minute}, base: "http://" + apiAddress + api.BasePath}
	var session api.SessionInfo
	a.await(http.MethodPost, "/auth/login", api.LoginRequest{Username: "admin", Password: password}, http.StatusOK, &session)
	a.csrf = session.CSRF
	return a
}

type deviceAnswer struct {
	status int
	header http.Header
	body   []byte
}

func (r deviceAnswer) key() string {
	var e struct{ Error struct{ Key string } }
	_ = json.Unmarshal(r.body, &e)
	return e.Error.Key
}

func (a *deviceAdmin) do(method, path string, body any) deviceAnswer {
	a.t.Helper()
	return deviceDo(a.t, a.client, method, a.base+path, body, func(h http.Header) {
		if a.csrf != "" {
			h.Set("X-Kudurru-CSRF", a.csrf)
		}
	})
}

func deviceDo(t *testing.T, client *http.Client, method, address string, body any, header func(http.Header)) deviceAnswer {
	t.Helper()
	out, err := deviceTry(t.Context(), client, method, address, body, header)
	if err != nil {
		t.Fatal(method, address, err)
	}
	return out
}

func deviceTry(ctx context.Context, client *http.Client, method, address string, body any, header func(http.Header)) (deviceAnswer, error) {
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	r, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(data))
	if err != nil {
		return deviceAnswer{}, err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if header != nil {
		header(r.Header)
	}
	res, err := client.Do(r)
	if err != nil {
		return deviceAnswer{}, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err = io.ReadAll(res.Body)
	return deviceAnswer{status: res.StatusCode, header: res.Header, body: data}, err
}

// await repeats a request while the node answers that it is not ready for it: right after
// the start every status that the controller writes is a new publication.
func (a *deviceAdmin) await(method, path string, body any, want int, out any) {
	a.t.Helper()
	var last deviceAnswer
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		last = a.do(method, path, body)
		if last.status == want {
			if out != nil {
				if err := json.Unmarshal(last.body, out); err != nil {
					a.t.Fatal(method, path, err)
				}
			}
			return
		}
		if last.status != http.StatusServiceUnavailable {
			break
		}
	}
	a.t.Fatalf("%s %s: status %d, want %d: %s", method, path, last.status, want, last.body)
}

func (a *deviceAdmin) want(method, path string, body any, status int, key string) deviceAnswer {
	a.t.Helper()
	got := a.do(method, path, body)
	if got.status != status || got.key() != key {
		a.t.Fatalf("%s %s: status %d key %q, want %d %q: %s", method, path, got.status, got.key(), status, key, got.body)
	}
	return got
}

// turnOn sets one endpoint and devices.enabled and waits for the listener.
func (a *deviceAdmin) turnOn(address string, more map[string]any) api.DeviceSetup {
	a.t.Helper()
	settings := map[string]any{"enabled": true, "endpoints": []map[string]any{{"id": "home", "dns": "https://" + address + deviceproto.DNSPath, "scope": "lan"}}}
	for k, v := range more {
		settings[k] = v
	}
	a.await(http.MethodPatch, "/settings", map[string]any{"devices": settings}, http.StatusOK, nil)
	return a.awaitListener(api.DeviceListenerListening)
}

func (a *deviceAdmin) awaitListener(state string) api.DeviceSetup {
	a.t.Helper()
	var setup api.DeviceSetup
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		a.await(http.MethodGet, "/devices/setup", nil, http.StatusOK, &setup)
		if setup.Listener.State == state {
			return setup
		}
	}
	a.t.Fatalf("the listener is %+v, want %s", setup.Listener, state)
	return setup
}

func (a *deviceAdmin) token(request map[string]any) api.DeviceTokenCreated {
	a.t.Helper()
	var out api.DeviceTokenCreated
	a.await(http.MethodPost, "/devices/tokens", request, http.StatusCreated, &out)
	return out
}

func (a *deviceAdmin) device(id string) api.DeviceInfo {
	a.t.Helper()
	var out api.DeviceInfo
	a.await(http.MethodGet, "/devices/"+id, nil, http.StatusOK, &out)
	return out
}

func (a *deviceAdmin) devices() api.DeviceList {
	a.t.Helper()
	var out api.DeviceList
	a.await(http.MethodGet, "/devices?limit=1000", nil, http.StatusOK, &out)
	return out
}

// testLaptop is one machine with the agent's part of the protocol.
type testLaptop struct {
	t         *testing.T
	bundle    deviceproto.Bundle
	secret    string // the enrollment token
	http      *http.Client
	api, dns  string
	machine   string
	wire, id  string // the credential
	device    deviceproto.EnrolledDevice
	config    *deviceproto.Config
	transport *http.Transport
}

// newLaptop opens a link. api replaces the address of the agent API, for a machine that
// reaches another node or the API server.
func newLaptop(t *testing.T, link, machine string) *testLaptop {
	t.Helper()
	bundle, err := deviceproto.ParseBundle(link)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := bundle.Resolve()[0]
	l := &testLaptop{t: t, bundle: bundle, secret: bundle.Token, api: endpoint.API, dns: endpoint.DNS, machine: machine}
	l.transport = &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: pinnedTLS(bundle.Pins), DialContext: laptopDialer().DialContext}
	t.Cleanup(l.transport.CloseIdleConnections)
	l.http = &http.Client{Transport: l.transport, Timeout: time.Minute}
	l.wire, l.id = devicecred.Generate(devicecred.FormHeader)
	return l
}

var laptopSources atomic.Uint32

// laptopDialer gives every laptop a source address of its own where the system lets it,
// because the limits of the agent API are per source.
func laptopDialer() *net.Dialer {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if runtime.GOOS == "linux" {
		n := laptopSources.Add(1)
		d.LocalAddr = &net.TCPAddr{IP: net.IPv4(127, 1, byte(n>>8), byte(n))} //nolint:gosec // G115: two bytes of a counter
	}
	return d
}

// pinnedTLS recognizes the server as the agent does: by its key, whatever name and date
// its certificate has.
func pinnedTLS(pins []string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyConnection: func(s tls.ConnectionState) error { //nolint:gosec // G402: the pin is the check
		return devicetls.Verify(s.PeerCertificates, pins)
	}}
}

// at makes the laptop talk to another node: base is https://host:port or http://host:port.
func (l *testLaptop) at(base string) *testLaptop {
	c := *l
	c.api, c.dns = base+deviceproto.BasePath, base+deviceproto.DNSPath
	return &c
}

func (l *testLaptop) call(method, path, authorization string, body any) deviceAnswer {
	l.t.Helper()
	return deviceDo(l.t, l.http, method, l.api+path, body, l.headers(authorization))
}

func (l *testLaptop) headers(authorization string) func(http.Header) {
	return func(h http.Header) {
		h.Set(deviceproto.HeaderFormat, "1")
		if authorization != "" {
			h.Set("Authorization", "Bearer "+authorization)
		}
	}
}

func (l *testLaptop) request() deviceproto.EnrollRequest {
	return deviceproto.EnrollRequest{
		Credential: deviceproto.NewCredential{ID: l.id, SHA256: devicecred.Hash(l.wire)}, Activation: deviceproto.ActivationToken,
		Device: deviceproto.DeviceFacts{Hostname: l.machine, Platform: deviceproto.PlatformLinux, OSVersion: "6.18", Arch: "amd64", AgentVersion: "1.0.0",
			Machine: deviceproto.MachineHash(l.bundle.Instance, l.machine)},
	}
}

// enrollOnce sends the request of the laptop; it is the same each time.
func (l *testLaptop) enrollOnce() deviceAnswer {
	l.t.Helper()
	return l.call(http.MethodPost, deviceproto.PathEnroll, l.secret, l.request())
}

func (l *testLaptop) enroll() *testLaptop {
	l.t.Helper()
	got := l.enrollOnce()
	for end := time.Now().Add(time.Minute); got.status == http.StatusServiceUnavailable && time.Now().Before(end); got = l.enrollOnce() {
		time.Sleep(100 * time.Millisecond)
	}
	if got.status != http.StatusCreated && got.status != http.StatusOK {
		l.t.Fatalf("enroll %s: %d %s", l.machine, got.status, got.body)
	}
	l.enrolled(got)
	return l
}

func (l *testLaptop) enrolled(got deviceAnswer) {
	l.t.Helper()
	var reply deviceproto.EnrollReply
	if err := deviceproto.DecodeStrict(got.body, &reply); err != nil {
		l.t.Fatalf("enroll reply: %v: %s", err, got.body)
	}
	l.device, l.config = reply.Device, reply.Config
}

// deviceReply is the answer to a DNS query.
type deviceReply struct {
	status int
	msg    *dns.Msg
	tag    string
}

// refusal is the text of a refusal for devices, or "".
func (r deviceReply) refusal() deviceproto.Refusal {
	if r.msg == nil || r.msg.IsEdns0() == nil {
		return ""
	}
	for _, o := range r.msg.IsEdns0().Option {
		if e, ok := o.(*dns.EDNS0_EDE); ok {
			if got, ok := deviceproto.ParseRefusal(r.msg.Rcode, e.InfoCode, e.ExtraText); ok {
				return got
			}
		}
	}
	return ""
}

func (r deviceReply) address() string {
	if r.msg == nil {
		return ""
	}
	for _, rr := range r.msg.Answer {
		if a, ok := rr.(*dns.A); ok {
			return a.A.String()
		}
	}
	return ""
}

func (l *testLaptop) ask(name string) (deviceReply, error) {
	return deviceQuery(l.t.Context(), l.http, l.dns, name, l.wire)
}

func deviceQuery(ctx context.Context, client *http.Client, address, name, credential string) (deviceReply, error) {
	q := new(dns.Msg)
	q.SetQuestion(name, dns.TypeA)
	q.SetEdns0(1232, false)
	q.Id = 0
	wire, err := q.Pack()
	if err != nil {
		return deviceReply{}, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(wire))
	if err != nil {
		return deviceReply{}, err
	}
	r.Header.Set("Content-Type", "application/dns-message")
	r.Header.Set("Accept", "application/dns-message")
	if credential != "" {
		r.Header.Set("Authorization", "Bearer "+credential)
	}
	res, err := client.Do(r)
	if err != nil {
		return deviceReply{}, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return deviceReply{}, err
	}
	out := deviceReply{status: res.StatusCode, tag: res.Header.Get(deviceproto.HeaderConfig)}
	if res.StatusCode == http.StatusOK {
		out.msg = new(dns.Msg)
		err = out.msg.Unpack(data)
	}
	return out, err
}

// resolves asks once; the first query of a laptop must work.
func (l *testLaptop) resolves() deviceReply {
	l.t.Helper()
	got, err := l.ask(devicesName)
	if err != nil || got.address() != devicesAddress {
		l.t.Fatalf("%s does not resolve: status %d refusal %q answer %v error %v", l.machine, got.status, got.refusal(), got.msg, err)
	}
	return got
}

func (l *testLaptop) refused(want deviceproto.Refusal) {
	l.t.Helper()
	got, err := l.ask(devicesName)
	if err != nil || got.refusal() != want {
		l.t.Fatalf("%s: status %d refusal %q answer %v error %v, want %q", l.machine, got.status, got.refusal(), got.msg, err, want)
	}
}

func (l *testLaptop) getConfig() (deviceproto.Config, deviceAnswer) {
	l.t.Helper()
	var cfg deviceproto.Config
	got := l.call(http.MethodGet, deviceproto.PathConfig, l.wire, nil)
	if got.status == http.StatusOK {
		if err := deviceproto.DecodeStrict(got.body, &cfg); err != nil {
			l.t.Fatal(err)
		}
	}
	return cfg, got
}

// devicesNode is a mounted node with devices turned on and its administrator.
type devicesNode struct {
	*deviceAdmin
	cfg   *config.Config
	stop  func()
	setup api.DeviceSetup
}

func startDevicesNode(t *testing.T, seats int, mutate func(*config.Config)) *devicesNode {
	t.Helper()
	cfg := devicesConfig(t)
	if mutate != nil {
		mutate(cfg)
	}
	key := ""
	if seats > 0 {
		key = deviceSeatsKey(t, seats)
	}
	n := &devicesNode{cfg: cfg, stop: startLicensedMount(t, cfg, key)}
	n.deviceAdmin = newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	n.setup = n.turnOn(cfg.Listeners.Devices.Address, nil)
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)
	return n
}

func (n *devicesNode) laptop(machine string) *testLaptop {
	n.t.Helper()
	return newLaptop(n.t, n.token(map[string]any{}).Link, machine)
}

func awaitDeviceZone(t *testing.T, address string) {
	t.Helper()
	client := &dns.Client{Timeout: time.Second}
	var last any
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		q := new(dns.Msg)
		q.SetQuestion(devicesName, dns.TypeA)
		got, _, err := client.Exchange(q, address)
		if err == nil && len(got.Answer) == 1 {
			return
		}
		if last = got; err != nil {
			last = err
		}
	}
	t.Fatalf("the zone is not served on %s: %v", address, last)
}

func (l *testLaptop) status(p deviceproto.Protection, gaps ...deviceproto.Gap) deviceproto.Status {
	reason := deviceproto.ReasonNone
	if p != deviceproto.ProtectionProtected {
		reason = deviceproto.ReasonServerUnreachable
	}
	if gaps == nil {
		gaps = []deviceproto.Gap{}
	}
	return deviceproto.Status{AgentVersion: "1.0.0", OSVersion: "6.18", Protection: p, Reason: reason, Since: deviceproto.NewTime(time.Now()),
		Strict: deviceproto.StrictOff, Endpoint: "home", Endpoints: []deviceproto.EndpointStatus{}, Gaps: gaps, Tamper: []deviceproto.Tamper{}}
}

func (l *testLaptop) sendStatus() deviceAnswer {
	l.t.Helper()
	return l.call(http.MethodPost, deviceproto.PathStatus, l.wire, l.status(deviceproto.ProtectionProtected))
}

func (l *testLaptop) leave() {
	l.t.Helper()
	if got := l.call(http.MethodDelete, deviceproto.PathDevice, l.wire, nil); got.status != http.StatusNoContent {
		l.t.Fatalf("leave: %d %s", got.status, got.body)
	}
}

// browser starts an enrollment without a token: the person confirms a code.
func (l *testLaptop) browser() deviceAnswer {
	l.t.Helper()
	request := l.request()
	request.Activation = deviceproto.ActivationBrowser
	return l.call(http.MethodPost, deviceproto.PathEnroll, "", request)
}

func (l *testLaptop) activationCode(got deviceAnswer) string {
	l.t.Helper()
	var reply deviceproto.EnrollReply
	if err := deviceproto.DecodeStrict(got.body, &reply); err != nil || reply.Activation == nil {
		l.t.Fatalf("no code: %v: %s", err, got.body)
	}
	l.device = reply.Device
	return reply.Activation.Code
}

func decodeInto(data []byte, out any) bool { return json.Unmarshal(data, out) == nil }
