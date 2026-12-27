package devices

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/runtimekinds"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

type certificateFunc = func(*tls.ClientHelloInfo) (*tls.Certificate, error)

// listen serves h over TLS as the devices listener does, HTTP/1.1 and HTTP/2, and
// returns its address.
func listen(t *testing.T, h http.Handler, certificate certificateFunc) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{
		Handler: h, ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0),
		TLSConfig:   &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certificate},
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context { ctx, _ = devicecred.NewConn(ctx); return ctx },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.ServeTLS(l, "", "")
	}()
	t.Cleanup(func() { _ = server.Close(); <-done })
	return l.Addr().String()
}

// pinnedClient is the network side of an agent. It knows the enrollment link and
// proves the server by its pins before it sends anything.
type pinnedClient struct {
	t        *testing.T
	endpoint deviceproto.Endpoint
	http     *http.Client
	protocol string // of the last answer
}

func newPinnedClient(t *testing.T, e deviceproto.Endpoint, pins []string) *pinnedClient {
	c := &pinnedClient{t: t, endpoint: e}
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // G402: VerifyConnection checks the pins
		VerifyConnection:   func(s tls.ConnectionState) error { return devicetls.Verify(s.PeerCertificates, pins) },
	}}
	c.http = &http.Client{Transport: transport, Timeout: 10 * time.Second}
	t.Cleanup(transport.CloseIdleConnections)
	return c
}

func (c *pinnedClient) do(method, path, bearer string, body any, header map[string]string) (answer, error) {
	c.t.Helper()
	var data []byte
	switch b := body.(type) {
	case nil:
	case string:
		data = []byte(b)
	default:
		var err error
		if data, err = deviceproto.Encode(b); err != nil {
			c.t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(context.Background(), method, c.endpoint.API+path, bytes.NewReader(data))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set(deviceproto.HeaderFormat, "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	c.protocol = resp.Proto
	reply, err := io.ReadAll(resp.Body)
	return answer{t: c.t, status: resp.StatusCode, header: resp.Header, body: reply}, err
}

func (c *pinnedClient) call(method, path, bearer string, body any, header map[string]string) answer {
	c.t.Helper()
	a, err := c.do(method, path, bearer, body, header)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	return a
}

// sqliteStore is the server's real store: Runner and Reader.
type sqliteStore struct{ *sqlite.Store }

type sqliteTx struct{ *sqlite.CommandTx }

func (tx sqliteTx) RecordAudit(ctx context.Context, e audit.Event) error {
	return tx.CommandTx.RecordAudit(ctx, sqlite.AuditEntry{
		Time: e.Time, Actor: e.Actor.String(), Action: e.Action, Result: string(e.Result), ClientIP: e.Request.IP,
		Key: store.Key{Kind: store.Kind(e.Resource.Kind), Name: e.Resource.Name},
	})
}

func (s sqliteStore) Run(ctx context.Context, _ Command, fn func(context.Context, Tx) error) error {
	return s.Command(ctx, s.Authority().Term, func(ctx context.Context, tx *sqlite.CommandTx) error { return fn(ctx, sqliteTx{tx}) })
}

func (s sqliteStore) DeviceByCredential(ctx context.Context, id string) (*devicev1.Device, error) {
	list, err := readDevices(ctx, s)
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if credentialOf(d, id) != nil {
			return d, nil
		}
	}
	return nil, store.ErrNotFound
}

// anyTxLicense is the license of the world for a Runner of another kind.
type anyTxLicense struct{ fakeLicense }

func (l anyTxLicense) CheckNew(_ context.Context, _ Tx, counted int) error {
	return l.Status().CheckDevices(counted)
}

func openStore(t *testing.T, now func() time.Time) sqliteStore {
	t.Helper()
	scheme, err := runtimekinds.NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	private := []store.Kind{}
	for _, k := range runtimekinds.Private() {
		private = append(private, store.Kind(k))
	}
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "kudurru.db"), sqlite.Options{Scheme: scheme, InternalKinds: private, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	group := &v1alpha1.ClientGroup{}
	group.Namespace, group.Name = "default", "default"
	if _, err := s.Apply(context.Background(), group, store.ApplyOptions{Manager: store.ManagerAPI}); err != nil {
		t.Fatal(err)
	}
	return sqliteStore{s}
}

// TestDeviceLife drives a device from the enrollment link to its removal, over real
// TLS, with a client that trusts nothing but the pins of the link, on the store of the
// tests and on SQLite.
func TestDeviceLife(t *testing.T) {
	t.Run("memory", func(t *testing.T) { deviceLife(t, newWorld(t)) })
	t.Run("sqlite", func(t *testing.T) {
		deviceLife(t, newWorld(t, func(o *Options) {
			db := openStore(t, o.Now)
			o.Runner, o.Reader, o.License = db, db, anyTxLicense{o.License.(fakeLicense)}
		}))
	})
}

func deviceLife(t *testing.T, w *world) {
	ctx := context.Background()
	certs := certificates(t, specKey, w.clock)
	var requests int
	var mu sync.Mutex
	address := listen(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.handler.ServeHTTP(rw, r)
	}), certs.GetCertificate)
	w.configure(func(c *config.Config) {
		c.Devices.Endpoints = []config.DeviceEndpoint{{ID: "home", DNS: "https://" + address + "/dns-query", Scope: "lan"}}
	})
	if !slices.Equal(certs.Pins(), w.service.opts.Pins()) {
		t.Fatalf("the listener has the pins %v", certs.Pins())
	}

	// The administrator makes a link; the agent needs nothing else.
	made, err := w.service.CreateDeviceToken(ctx, api.DeviceTokenRequest{Description: "Dana's laptop"}, admin)
	if err != nil {
		t.Fatal(err)
	}
	link, err := deviceproto.ParseBundle(made.Link)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := link.Resolve()[0]
	if endpoint.Trust != deviceproto.TrustPin {
		t.Fatalf("endpoint %+v", endpoint)
	}

	// Another server at the same address gets no token.
	others, err := devicetls.Pins(bytes.Repeat([]byte{7}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newPinnedClient(t, endpoint, others).do("GET", "/hello", link.Token, nil, nil); !errors.Is(err, devicetls.ErrPinMismatch) {
		t.Fatalf("a client with other pins got %v", err)
	}
	mu.Lock()
	if requests != 0 {
		t.Fatal("the client sent its token before it had proved the server")
	}
	mu.Unlock()

	agent := newPinnedClient(t, endpoint, link.Pins)
	hello, err := deviceproto.DecodeHello(agent.call("GET", "/hello", link.Token, nil, nil).want(200, "").body)
	if err != nil || hello.Instance != link.Instance || agent.protocol != "HTTP/2.0" {
		t.Fatalf("hello %+v over %s, %v", hello, agent.protocol, err)
	}

	laptop := newMachine("danas-laptop")
	reply := agent.call("POST", "/enroll", link.Token, laptop.request(deviceproto.ActivationToken), nil).enrolled(201)
	if reply.Device.ID != laptop.deviceID() || reply.Device.State != deviceproto.StateActive || reply.Config == nil {
		t.Fatalf("enrolled as %+v", reply)
	}
	again := agent.call("POST", "/enroll", link.Token, laptop.request(deviceproto.ActivationToken), nil).enrolled(200)
	if again.Device != reply.Device {
		t.Errorf("the same request again gave %+v", again.Device)
	}

	var cfg deviceproto.Config
	a := agent.call("GET", "/config", laptop.credential, nil, nil).want(200, "")
	a.into(&cfg)
	if cfg.Tag != reply.Config.Tag || len(cfg.Endpoints) != 1 || cfg.Endpoints[0].DNS != endpoint.DNS || !slices.Equal(cfg.Pins, link.Pins) {
		t.Errorf("config %+v", cfg)
	}
	if a = agent.call("GET", "/config", laptop.credential, nil, map[string]string{"If-None-Match": a.header.Get("ETag")}); a.status != 304 || len(a.body) != 0 {
		t.Errorf("the same config again: %d %s", a.status, a.body)
	}

	w.wait(time.Minute)
	if a = agent.call("POST", "/status", laptop.credential, specStatus, nil); a.status != 204 {
		t.Fatalf("status: %d %s", a.status, a.body)
	}
	info, err := w.service.GetDevice(ctx, reply.Device.ID)
	if err != nil || info.Status == nil || info.Status.Protection != "protected" || !strings.HasPrefix(info.Status.Address, "127.0.0.") {
		t.Fatalf("the administrator sees %+v, %v", info, err)
	}

	w.configure(func(c *config.Config) { c.Devices.CredentialMaxAge = config.Duration(24 * time.Hour) })
	w.wait(24 * time.Hour)
	agent.call("GET", "/config", laptop.credential, nil, nil).want(200, "").into(&cfg)
	if !cfg.Rotate {
		t.Fatal("the credential is not due")
	}
	old := laptop.credential
	laptop.credential = newMachine("next").credential
	next := deviceproto.RotateRequest{Credential: laptop.request("").Credential}
	agent.call("POST", "/rotate", old, next, nil).want(200, "").into(&cfg)
	if cfg.Rotate {
		t.Error("the new credential is due again")
	}
	agent.call("GET", "/config", laptop.credential, nil, nil).want(200, "").into(&cfg)

	if a = agent.call("DELETE", "/device", laptop.credential, nil, nil); a.status != 204 {
		t.Fatalf("leave: %d %s", a.status, a.body)
	}
	for _, credential := range []string{old, laptop.credential} {
		agent.call("GET", "/config", credential, nil, nil).want(401, "device_unknown")
	}
	list, err := w.service.ListDevices(ctx, api.DeviceFilter{})
	if err != nil || len(list.Items) != 0 || list.Enrollment.InUse != 0 {
		t.Errorf("after the end: %+v, %v", list, err)
	}
}

// authorities issues certificates that computers trust (webpki) in these tests.
type authorities struct {
	t    *testing.T
	pool *x509.CertPool
	root *x509.Certificate
	key  crypto.Signer
}

func newAuthorities(t *testing.T) *authorities {
	a := &authorities{t: t, pool: x509.NewCertPool()}
	a.root, a.key = a.issue(&x509.Certificate{Subject: pkix.Name{CommonName: "Example Root"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign})
	a.pool.AddCert(a.root)
	return a
}

func (a *authorities) issue(c *x509.Certificate) (*x509.Certificate, crypto.Signer) {
	a.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		a.t.Fatal(err)
	}
	c.SerialNumber = big.NewInt(1)
	c.NotBefore = specTime.AddDate(0, 0, -1)
	if c.NotAfter.IsZero() {
		c.NotAfter = specTime.AddDate(0, 0, 30)
	}
	parent, signer := a.root, a.key
	if parent == nil {
		parent, signer = c, crypto.Signer(key)
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent, key.Public(), signer)
	if err != nil {
		a.t.Fatal(err)
	}
	out, err := x509.ParseCertificate(der)
	if err != nil {
		a.t.Fatal(err)
	}
	return out, key
}

// of is the certificate of a web server.
func (a *authorities) of(name string, until time.Time) certificateFunc {
	cert, key := a.issue(&x509.Certificate{DNSNames: []string{name}, NotAfter: until, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	served := &tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key}
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return served, nil }
}

// TestSetupCheck is every result of dev-docs/device-agent.md 8.2 and the hint that says
// what to do. The network is a table of addresses.
func TestSetupCheck(t *testing.T) {
	var mu sync.Mutex
	network := map[string]string{} // address asked for: listener
	var dialed []string
	trusted := newAuthorities(t)
	w := newWorld(t, func(o *Options) {
		o.Roots = trusted.pool
		o.Dial = func(ctx context.Context, protocol, address string) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, address)
			to, ok := network[address]
			mu.Unlock()
			if !ok {
				return nil, errors.New("no route to host")
			}
			return (&net.Dialer{}).DialContext(ctx, protocol, to)
		}
	})

	asked := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(dialed)
	}

	// Three nodes: this server, one with the same key and another instance, and one with
	// another key.
	other := newWorld(t, func(o *Options) {
		o.Instance = func(context.Context) (string, error) { return "0b0b0b0b-0000-4000-8000-000000000000", nil }
	})
	derived := certificates(t, specKey, w.clock).GetCertificate
	stranger := certificates(t, bytes.Repeat([]byte{7}, 32), w.clock).GetCertificate
	proxy := trusted.of("dns.home.example", time.Time{})

	page := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the check sent a credential")
		}
		_, _ = io.WriteString(rw, "<title>secret of another server</title>")
	})
	here := listen(t, w.handler, derived)
	redirect := http.RedirectHandler("https://"+here+deviceproto.BasePath+"/hello", http.StatusTemporaryRedirect)
	plain, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	web := &http.Server{Handler: page, ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = web.Serve(plain) }()
	t.Cleanup(func() { _ = web.Close() })

	const lan, away = "192.168.1.10:8443", "dns.home.example:8443"
	home := api.DeviceEndpointSetting{ID: "home", DNS: "https://" + lan + "/dns-query", Scope: "lan"}
	public := api.DeviceEndpointSetting{ID: "away", DNS: "https://" + away + "/dns-query", Scope: "public"}
	with := func(e api.DeviceEndpointSetting, change func(*api.DeviceEndpointSetting)) api.DeviceEndpointSetting {
		change(&e)
		return e
	}
	webpki := func(e *api.DeviceEndpointSetting) { e.Trust = "webpki" }

	for name, tc := range map[string]struct {
		network      map[string]string
		endpoint     api.DeviceEndpointSetting
		result       string
		hint         string
		inconclusive bool
		dialed       []string
	}{
		"this server":         {map[string]string{lan: here}, home, "ok", "", false, []string{lan}},
		"by its name":         {map[string]string{away: here}, public, "ok", "", false, []string{away}},
		"behind a proxy":      {map[string]string{away: listen(t, w.handler, proxy)}, with(public, webpki), "ok", "", false, []string{away}},
		"another instance":    {map[string]string{lan: listen(t, other.handler, derived)}, home, "wrong_server", hintWrongServer, false, nil},
		"another page":        {map[string]string{lan: listen(t, page, derived)}, home, "wrong_server", hintWrongServer, false, nil},
		"a redirect":          {map[string]string{lan: listen(t, redirect, derived)}, home, "wrong_server", hintWrongServer, false, []string{lan}},
		"no TLS":              {map[string]string{lan: plain.Addr().String()}, home, "wrong_server", hintWrongServer, false, nil},
		"another key":         {map[string]string{lan: listen(t, w.handler, stranger)}, home, "bad_certificate", hintStranger, false, nil},
		"a proxy, pins":       {map[string]string{away: listen(t, w.handler, proxy)}, public, "bad_certificate", hintProxy, false, nil},
		"derived, webpki":     {map[string]string{away: here}, with(public, webpki), "bad_certificate", hintOwn, false, nil},
		"of another name":     {map[string]string{away: listen(t, w.handler, trusted.of("example.com", time.Time{}))}, with(public, webpki), "bad_certificate", hintUntrusted, false, nil},
		"an expired one":      {map[string]string{away: listen(t, w.handler, trusted.of("dns.home.example", specTime.Add(-time.Minute)))}, with(public, webpki), "bad_certificate", hintUntrusted, false, nil},
		"of no authority":     {map[string]string{away: listen(t, w.handler, stranger)}, with(public, webpki), "bad_certificate", hintUntrusted, false, nil},
		"nothing at home":     {nil, home, "unreachable", hintUnreachable, false, nil},
		"nothing from inside": {nil, public, "unreachable", hintInconclusive, true, nil},
		"the second address": {map[string]string{"10.0.0.2:8443": here}, with(home, func(e *api.DeviceEndpointSetting) {
			e.DNS, e.Addresses = "https://dns.home.example:8443/dns-query", []string{"10.0.0.1", "10.0.0.2"}
		}), "ok", "", false, []string{"10.0.0.1:8443", "10.0.0.2:8443"}},
		"api elsewhere": {map[string]string{"dns.home.example:443": listen(t, page, proxy), lan: here}, with(home, func(e *api.DeviceEndpointSetting) {
			e.DNS, e.API, e.Trust = "https://dns.home.example/dns-query", "https://"+lan+"/kudurru-agent/v1", "webpki"
		}), "bad_certificate", hintOwn, false, []string{"dns.home.example:443", lan}},
		"api elsewhere, dns wrong": {map[string]string{"dns.home.example:443": listen(t, page, stranger), lan: here}, with(home, func(e *api.DeviceEndpointSetting) {
			e.DNS, e.API, e.Trust = "https://dns.home.example/dns-query", "https://"+lan+"/kudurru-agent/v1", "webpki"
		}), "bad_certificate", hintUntrusted, false, []string{"dns.home.example:443"}},
		"api elsewhere, dns away": {map[string]string{lan: here}, with(home, func(e *api.DeviceEndpointSetting) {
			e.DNS, e.API = "https://dns.home.example/dns-query", "https://"+lan+"/kudurru-agent/v1"
		}), "unreachable", hintUnreachable, false, []string{"dns.home.example:443"}},
	} {
		t.Run(name, func(t *testing.T) {
			mu.Lock()
			network, dialed = tc.network, nil
			mu.Unlock()
			got, err := w.service.CheckDeviceSetup(context.Background(), []api.DeviceEndpointSetting{tc.endpoint})
			if err != nil {
				t.Fatal(err)
			}
			want := api.DeviceCheckResult{ID: tc.endpoint.ID, Result: tc.result, Hint: tc.hint, Inconclusive: tc.inconclusive}
			if len(got) != 1 || got[0] != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
			if to := asked(); tc.dialed != nil && !slices.Equal(to, tc.dialed) {
				t.Errorf("dialed %v", to)
			}
		})
	}

	// Without a list it checks what is saved, in that order.
	mu.Lock()
	network = map[string]string{lan: here}
	mu.Unlock()
	got, err := w.service.CheckDeviceSetup(context.Background(), nil)
	if err != nil || len(got) != 2 || got[0].ID != "home" || got[0].Result != "ok" || got[1].ID != "away" || !got[1].Inconclusive {
		t.Errorf("saved endpoints: %+v, %v", got, err)
	}

	// An endpoint that no agent could use is refused before a connection.
	for _, bad := range []api.DeviceEndpointSetting{
		{ID: "home", DNS: "http://192.168.1.10/dns-query"}, {ID: "Home!", DNS: home.DNS}, {ID: "home", DNS: home.DNS, Trust: "none"},
		{ID: "home", DNS: home.DNS, Addresses: []string{"dns.home.example"}}, {ID: "home", DNS: home.DNS, API: "https://192.168.1.10:8443/other"},
	} {
		mu.Lock()
		dialed = nil
		mu.Unlock()
		_, err := w.service.CheckDeviceSetup(context.Background(), []api.DeviceEndpointSetting{bad})
		refused(t, err, http.StatusBadRequest, api.KeyInvalid)
		if to := asked(); len(to) != 0 {
			t.Errorf("%+v: dialed %v", bad, to)
		}
	}
}

// TestSetupCheckEnds: a server that takes the connection and stays silent ends with the
// time of the caller.
func TestSetupCheckEnds(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	w := newWorld(t, func(o *Options) {
		o.Dial = func(ctx context.Context, protocol, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, protocol, silent.Addr().String())
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := w.service.CheckDeviceSetup(ctx, nil)
	if err != nil || len(got) != 2 || got[0].Result != "unreachable" || got[1].Result != "unreachable" {
		t.Errorf("got %+v, %v", got, err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("it took %s", took)
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(2, time.Minute)
	for i, want := range []bool{true, true, false, false} {
		if retry, ok := l.take("a", specTime.Add(time.Duration(i)*time.Second)); ok != want || retry != time.Minute-time.Duration(i)*time.Second {
			t.Errorf("event %d: %v, %v", i, retry, ok)
		}
	}
	if _, ok := l.take("b", specTime); !ok {
		t.Error("one source spent the limit of another")
	}
	if _, full := l.full("a", specTime.Add(59*time.Second)); !full {
		t.Error("the window ended early")
	}
	if _, full := l.full("a", specTime.Add(time.Minute)); full {
		t.Error("the window did not end")
	}
	if _, full := l.full("a", specTime.Add(-time.Hour)); full {
		t.Error("a clock that was put back locks a source out")
	}
	l.forget("a")
	if _, ok := l.take("a", specTime); !ok {
		t.Error("forget")
	}

	// first gives the number of the hidden ones once, in the window after.
	h := newLimiter(1, time.Hour)
	for i, want := range []struct {
		at     time.Duration
		missed int
		first  bool
	}{{0, 0, true}, {time.Minute, 0, false}, {2 * time.Minute, 0, false}, {61 * time.Minute, 2, true}, {5 * time.Hour, 0, true}} {
		if missed, first := h.first("a", specTime.Add(want.at)); first != want.first || first && missed != want.missed {
			t.Errorf("%d: %d, %v", i, missed, first)
		}
	}

	// The memory has a limit, and old windows go by themselves.
	l = newLimiter(1, time.Minute)
	for i := range maxWindows + 10 {
		l.take(numberedID(i), specTime)
	}
	if len(l.entries) != maxWindows || l.order.Len() != maxWindows {
		t.Errorf("%d windows", len(l.entries))
	}
	if _, full := l.full(numberedID(0), specTime); full {
		t.Error("the oldest window is still there")
	}
	if _, full := l.full(numberedID(maxWindows+9), specTime); !full {
		t.Error("the newest window is gone")
	}
	l.take("later", specTime.Add(2*time.Minute))
	if len(l.entries) != 1 || l.order.Len() != 1 {
		t.Errorf("%d windows are left", len(l.entries))
	}
}

func TestSource(t *testing.T) {
	for address, want := range map[string]string{
		"192.168.1.57": "192.168.1.57", "::ffff:192.168.1.57": "192.168.1.57", "2001:db8:1:2:3::4": "2001:db8:1:2::/64", "fe80::1%eth0": "fe80::/64",
	} {
		if got := source(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %s", address, got)
		}
	}
	if source(netip.Addr{}) != "unknown" {
		t.Error("no address")
	}
}
