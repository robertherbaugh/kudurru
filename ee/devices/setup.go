package devices

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
)

const (
	// checkTimeout ends the setup check, all endpoints together.
	checkTimeout = 5 * time.Second
	// maxCandidates bounds the suggestions; a machine with many bridges has dozens of
	// addresses.
	maxCandidates = 8
	// defaultPort is the port of the devices listener without another setting.
	defaultPort = "8443"
)

// DeviceSetup implements api.Devices (dev-docs/device-agent.md 8.2).
func (s *Service) DeviceSetup(ctx context.Context, host string) (*api.DeviceSetup, error) {
	cfg, err := s.opts.Settings(ctx)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	instance, err := s.instance(ctx)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	devices, err := readDevices(ctx, s.opts.Reader)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	endpoints := cfg.DeviceEndpoints()
	out := &api.DeviceSetup{
		Enabled: cfg.Devices.Enabled, Listener: api.DeviceListenerState{State: api.DeviceListenerOff},
		Endpoints: []api.DeviceEndpointSetting{}, Pins: append([]string{}, s.opts.Pins()...), Enrollment: s.seats(devices),
		Warnings: []api.DeviceWarning{}, Instance: instance, InstanceSaved: cfg.Devices.Instance != "",
	}
	if s.opts.Listener != nil {
		out.Listener = s.opts.Listener()
	}
	public := map[string]bool{}
	for i, e := range cfg.Devices.Endpoints {
		setting := api.DeviceEndpointSetting{ID: e.ID, DNS: e.DNS, API: e.API, Addresses: append([]string{}, e.Addresses...), Trust: e.Trust, Scope: e.Scope}
		if setting.Trust == "" {
			setting.Trust = config.DeviceTrustAuto
		}
		out.Endpoints = append(out.Endpoints, setting)
		public[e.ID] = endpoints[i].Scope == deviceproto.ScopePublic
	}
	out.Outside = s.fleet(ctx).outside(public)
	out.Candidates = s.candidates(ctx, host, cfg.Listeners.Devices.Address)

	if len(endpoints) > 0 {
		groups, err := s.closedGroups(ctx)
		if err != nil {
			return nil, s.problem(ctx, err)
		}
		out.Warnings = append(out.Warnings, awayWarnings(endpoints, false)...)
		if len(groups) > 0 {
			out.Warnings = append(out.Warnings, awayWarnings(endpoints, true)...)
		}
	}
	if cfg.Devices.Enabled && cfg.Devices.Instance == "" {
		out.Warnings = append(out.Warnings, api.DeviceWarning{
			Key:     api.DeviceWarnInstanceNotSaved,
			Message: "Save devices.instance: " + instance + ". Without it every enrolled device refuses this server after a move to a new store.",
		})
	}
	if cfg.Devices.Enabled && cfg.Devices.Enrollment.Browser && len(endpoints) > 0 {
		bundle, err := s.bundle(ctx, endpoints)
		if err != nil {
			return nil, s.problem(ctx, err)
		}
		if out.Bundle, err = bundle.Encode(); err != nil {
			s.opts.Logger.WarnContext(ctx, "devices.endpoints gives no enrollment link", "error", err)
		}
	}
	return out, nil
}

// candidates suggests the first endpoint, best first: the private address behind the
// name that the administrator's browser used, that name, and the private addresses of
// this machine. In a container only the first two mean anything. Loopback, localhost
// and .local lead to the laptop itself or need multicast DNS and are never offered.
func (s *Service) candidates(ctx context.Context, host, listen string) []api.DeviceCandidate {
	out := []api.DeviceCandidate{}
	if listen == "" {
		return out
	}
	port := defaultPort
	if _, p, err := net.SplitHostPort(listen); err == nil && p != "" && p != "0" {
		port = p
	}
	add := func(host, source string) {
		dns := (&url.URL{Scheme: "https", Host: net.JoinHostPort(host, port), Path: deviceproto.DNSPath}).String()
		known := slices.ContainsFunc(out, func(c api.DeviceCandidate) bool { return c.DNS == dns })
		if !known && len(out) < maxCandidates && deviceproto.CheckURL(dns) == nil {
			out = append(out, api.DeviceCandidate{DNS: dns, Source: source})
		}
	}

	const browser, node = "browser", "interface"
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if a, err := netip.ParseAddr(host); err == nil {
		if a = a.Unmap(); a.IsGlobalUnicast() && a.Zone() == "" {
			add(a.String(), browser)
		}
	} else if host != "" && !localName(host) {
		lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
		found, _ := s.lookup(lookup, host)
		cancel()
		for _, a := range found {
			if a = a.Unmap(); a.IsPrivate() {
				add(a.String(), browser)
			}
		}
		add(host, browser)
	}
	addresses := s.opts.Interfaces
	if addresses == nil {
		addresses = interfaceAddresses
	}
	found, _ := addresses()
	for _, a := range found {
		if a = a.Unmap(); a.IsPrivate() {
			add(a.String(), node)
		}
	}
	return out
}

// localName reports whether a name means the machine itself or multicast DNS.
func localName(host string) bool {
	last := host[strings.LastIndexByte(host, '.')+1:]
	return last == "localhost" || last == "local"
}

func (s *Service) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if s.opts.Lookup != nil {
		return s.opts.Lookup(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func interfaceAddresses() ([]netip.Addr, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	container := inContainer("/")
	var out []netip.Addr
	for _, i := range all {
		if container && containerOnly("/sys/class/net", i) {
			continue
		}
		list, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out = append(out, p.Addr())
			}
		}
	}
	return out, nil
}

// inContainer reports whether this process runs in a container of Docker, Podman or
// Kubernetes. root is the root of the file system.
func inContainer(root string) bool {
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return true
	}
	for _, mark := range []string{".dockerenv", "run/.containerenv"} {
		if _, err := os.Stat(filepath.Join(root, mark)); err == nil {
			return true
		}
	}
	return false
}

// containerOnly reports whether an interface is the inner end of a pair whose other end is
// in the network of the host. Its address means nothing to a laptop. With the network of the
// host the interfaces of the machine itself are there, and they link to themselves.
func containerOnly(sys string, i net.Interface) bool {
	link, err := os.ReadFile(filepath.Join(sys, i.Name, "iflink")) //nolint:gosec // G304: a file of the kernel
	return err == nil && strings.TrimSpace(string(link)) != strconv.Itoa(i.Index)
}

// The hints of dev-docs/device-agent.md 8.2.
const (
	hintProxy        = "Something in front of kudurru ends TLS here. Set `trust: webpki` for this endpoint."
	hintOwn          = "This is the certificate that kudurru makes itself. Set `trust: pin` for this endpoint."
	hintUntrusted    = "The certificate is not valid for this name, has expired, or no authority that computers trust has issued it."
	hintStranger     = "Another certificate than the one of this server answers here. Check the address and the port forwarding."
	hintWrongServer  = "Something else than this server answers here. Check the address, the port forwarding and the path of the agent API."
	hintInconclusive = "Turn off Wi-Fi on the laptop and use a phone's hotspot. The agent reports the result."
	hintUnreachable  = "Nothing answers at this address. Check that the port is published and that no firewall blocks it."
)

// CheckDeviceSetup implements api.Devices.
func (s *Service) CheckDeviceSetup(ctx context.Context, settings []api.DeviceEndpointSetting) ([]api.DeviceCheckResult, error) {
	saved, err := s.opts.Settings(ctx)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	instance, err := s.instance(ctx)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	cfg := *saved
	if len(settings) > 0 {
		cfg.Devices.Endpoints = nil
		for _, e := range settings {
			cfg.Devices.Endpoints = append(cfg.Devices.Endpoints, config.DeviceEndpoint{ID: e.ID, DNS: e.DNS, API: e.API, Addresses: e.Addresses, Trust: e.Trust, Scope: e.Scope})
		}
	}
	endpoints := cfg.DeviceEndpoints()
	for _, e := range endpoints {
		if err := e.Validate(); err != nil {
			return nil, invalid("%s", strings.TrimPrefix(err.Error(), deviceproto.ErrInvalid.Error()+": "))
		}
	}
	check := endpointCheck{s: s, instance: instance, pins: s.opts.Pins()}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	out := make([]api.DeviceCheckResult, len(endpoints))
	var wg sync.WaitGroup
	for i, e := range endpoints {
		wg.Go(func() {
			out[i].ID = e.ID
			out[i].Result, out[i].Hint = check.run(ctx, e)
			out[i].Inconclusive = out[i].Result == api.DeviceCheckUnreachable && e.Scope == deviceproto.ScopePublic
			if out[i].Inconclusive {
				out[i].Hint = hintInconclusive
			}
		})
	}
	wg.Wait()
	return out, nil
}

type endpointCheck struct {
	s        *Service
	instance string
	pins     []string
}

// run makes the call that an agent makes first: it proves the server by the trust rule
// of the endpoint and asks GET /hello, here with the check header. Nothing of what the
// other side sends goes into the answer.
func (c endpointCheck) run(ctx context.Context, e deviceproto.Endpoint) (result, hint string) {
	if !deviceproto.SameOrigin(e.DNS, e.API) {
		// The two are different servers, and /hello proves only the second.
		proof := c.proof(e, e.DNS)
		conn, err := c.dial(e)(ctx, "tcp", hostPort(e.DNS))
		if err != nil {
			return api.DeviceCheckUnreachable, hintUnreachable
		}
		session := tls.Client(conn, proof.config())
		err = session.HandshakeContext(ctx)
		_ = session.Close()
		if err != nil {
			return proof.failure(err)
		}
	}

	proof := c.proof(e, e.API)
	client := &http.Client{
		// No proxy, no redirect, no kept connection.
		Transport: &http.Transport{
			DialContext: c.dial(e), TLSClientConfig: proof.config(), DisableKeepAlives: true, ForceAttemptHTTP2: true,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.API+deviceproto.PathHello, nil)
	if err != nil {
		return api.DeviceCheckUnreachable, hintUnreachable
	}
	req.Header.Set(deviceproto.HeaderCheck, deviceproto.SignCheck(c.s.checkKey, c.s.opts.Now()))
	resp, err := client.Do(req)
	if err != nil {
		return proof.failure(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, deviceproto.MaxReplyBytes))
	if err != nil {
		return api.DeviceCheckUnreachable, hintUnreachable
	}
	hello, err := deviceproto.DecodeHello(data)
	if err != nil || resp.StatusCode != http.StatusOK || hello.Instance != c.instance {
		return api.DeviceCheckWrongServer, hintWrongServer
	}
	return api.DeviceCheckOK, ""
}

// dial connects to the fixed addresses of an endpoint, else to the host of its URL.
func (c endpointCheck) dial(e deviceproto.Endpoint) func(context.Context, string, string) (net.Conn, error) {
	dial := c.s.opts.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	if len(e.Addresses) == 0 {
		return dial
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		var errs error
		for _, a := range e.Addresses {
			conn, err := dial(ctx, network, net.JoinHostPort(a, port))
			if err == nil {
				return conn, nil
			}
			errs = errors.Join(errs, err)
		}
		return nil, errs
	}
}

func hostPort(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// proof checks the certificate of one host and remembers what was wrong with it. The
// transport verifies in a goroutine of its own, which can outlive a request whose time
// is up.
type proof struct {
	endpointCheck
	trust  deviceproto.Trust
	host   string
	failed atomic.Pointer[string] // hint of the refusal
}

func (c endpointCheck) proof(e deviceproto.Endpoint, link string) *proof {
	p := &proof{endpointCheck: c, trust: e.Trust}
	if u, err := url.Parse(link); err == nil {
		p.host = u.Hostname()
	}
	return p
}

func (p *proof) config() *tls.Config {
	// nosemgrep: problem-based-packs.insecure-transport.go-stdlib.bypass-tls-verification.bypass-tls-verification -- VerifyConnection applies the trust rule of the endpoint to every connection: the pinned key, or authority, name and dates
	return &tls.Config{
		ServerName: p.host,
		MinVersion: tls.VersionTLS12,
		// VerifyConnection applies the trust rule of the endpoint in place of the
		// standard check, and knows afterwards which rule failed.
		InsecureSkipVerify: true, //nolint:gosec // G402: verified by VerifyConnection
		VerifyConnection: func(state tls.ConnectionState) error {
			pinned := devicetls.Verify(state.PeerCertificates, p.pins) == nil
			valid := p.webpki(state.PeerCertificates)
			failed := hintUntrusted
			switch {
			case p.trust == deviceproto.TrustPin && pinned, p.trust == deviceproto.TrustWebPKI && valid:
				return nil
			case p.trust == deviceproto.TrustPin && valid:
				failed = hintProxy
			case p.trust == deviceproto.TrustPin:
				failed = hintStranger
			case pinned:
				failed = hintOwn
			}
			p.failed.Store(&failed)
			return errors.New("the certificate does not prove this server")
		},
	}
}

// webpki is the check of a browser: authority, name and dates.
func (p *proof) webpki(chain []*x509.Certificate) bool {
	if len(chain) == 0 {
		return false
	}
	others := x509.NewCertPool()
	for _, c := range chain[1:] {
		others.AddCert(c)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{DNSName: p.host, Roots: p.s.opts.Roots, Intermediates: others, CurrentTime: p.s.opts.Now()})
	return err == nil
}

// failure sorts the error of a connection.
func (p *proof) failure(err error) (result, hint string) {
	var plain tls.RecordHeaderError
	if failed := p.failed.Load(); failed != nil {
		return api.DeviceCheckBadCertificate, *failed
	}
	switch {
	case errors.As(err, &plain), errors.Is(err, http.ErrSchemeMismatch): // something without TLS answers
		return api.DeviceCheckWrongServer, hintWrongServer
	}
	return api.DeviceCheckUnreachable, hintUnreachable
}
