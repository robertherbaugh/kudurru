package dnsserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/devicegate"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/dnsserver/internal/testcert"
	"github.com/robertherbaugh/kudurru/internal/dnsserver/proxyproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
	"github.com/robertherbaugh/kudurru/internal/stages/control"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
	"github.com/robertherbaugh/kudurru/internal/stages/ingress"
)

// devicePath is the query path of a node with managed devices: the real stages that
// deal with a credential, in front of a local answer, and what they made of the last
// queries.
type devicePath struct {
	index atomic.Pointer[policy.Index]
	gate  *devicegate.Gate

	mu   sync.Mutex
	seen []pipeline.Client
}

func (p *devicePath) Index() *policy.Index { return p.index.Load() }

func (p *devicePath) Observe(r *pipeline.Request, _ *pipeline.Response, _ error, _ time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, r.Client)
}

func (p *devicePath) last(t *testing.T) pipeline.Client {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seen) == 0 {
		t.Fatal("no query reached the pipeline")
	}
	return p.seen[len(p.seen)-1]
}

func (p *devicePath) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seen)
}

// set publishes an index with these devices. The address 127.0.0.1 belongs to a group
// of its own, so that a query identified by address is noticed.
func (p *devicePath) set(devices ...*devicev1.Device) {
	group := func(name string, clients ...v1alpha1.ClientMatcher) *v1alpha1.ClientGroup {
		return &v1alpha1.ClientGroup{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: v1alpha1.ClientGroupSpec{Clients: clients}}
	}
	p.index.Store(policy.Build(policy.Input{
		ClientGroups: []*v1alpha1.ClientGroup{group("default", v1alpha1.ClientMatcher{CIDR: "0.0.0.0/0"}), group("roaming"), group("host", v1alpha1.ClientMatcher{IP: "127.0.0.1"})},
		Devices:      policy.DeviceSet{Enabled: true, Devices: devices},
	}, policy.Options{}))
}

func newDevicePath(devices ...*devicev1.Device) *devicePath {
	p := &devicePath{gate: devicegate.New(devicegate.Options{QPS: 1000, Burst: 1000})}
	p.set(devices...)
	return p
}

func (p *devicePath) start(t *testing.T, o fixtureOpts) *fixture {
	t.Helper()
	id := identify.New(p, nil)
	o.stages = []pipeline.Stage{
		&ingress.Stage{NodeID: "node-a", Device: id.DeviceVerified}, id,
		control.New(control.Options{Identity: &control.Identity{NodeID: "node-a", Version: "1.2.3"}, Devices: p.gate, DeviceExempt: id.RateLimitExempt}), localAnswer{},
	}
	o.handler = func(h *Handler) { h.Chain.Observe(p) }
	return startFixture(t, o)
}

// deviceClients are an HTTP/1.1, an HTTP/2 and an HTTP/3 client of f.
func deviceClients(t *testing.T, f *fixture) map[string]*http.Client {
	t.Helper()
	h3 := &http3.Transport{TLSClientConfig: (&tlsPool{f.cert}).client()}
	t.Cleanup(func() { _ = h3.Close() })
	return map[string]*http.Client{"HTTP/1.1": dohClient(t, f, false), "HTTP/2": dohClient(t, f, true), "HTTP/3": {Transport: h3, Timeout: 5 * time.Second}}
}

func (f *fixture) base(client string) string {
	if client == "HTTP/3" {
		return "https://" + f.addr(ProtoDoH3)
	}
	return "https://" + f.addr(ProtoDoH)
}

type httpAnswer struct {
	status int
	header http.Header
	body   []byte
	msg    *dns.Msg // of a 200
}

// ask sends the question q to path. Every value of authorization is a header of its own.
func ask(t *testing.T, c *http.Client, method, url string, q *dns.Msg, authorization ...string) httpAnswer {
	t.Helper()
	a, err := tryAsk(t.Context(), c, method, url, q, authorization...)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func tryAsk(ctx context.Context, c *http.Client, method, url string, q *dns.Msg, authorization ...string) (a httpAnswer, err error) {
	wire, err := q.Copy().Pack() // Pack writes into the OPT record, and callers share q
	if err != nil {
		return a, err
	}
	var body io.Reader
	if method == http.MethodPost {
		body = bytes.NewReader(wire)
	} else {
		url += "?dns=" + base64.RawURLEncoding.EncodeToString(wire)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return a, err
	}
	req.Header.Set("Content-Type", dohMIME)
	for _, v := range authorization {
		req.Header.Add("Authorization", v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return a, err
	}
	defer func() { _ = resp.Body.Close() }()
	a.status, a.header = resp.StatusCode, resp.Header
	if a.body, err = io.ReadAll(resp.Body); err != nil {
		return a, err
	}
	if a.status == http.StatusOK {
		a.msg = new(dns.Msg)
		err = a.msg.Unpack(a.body)
	}
	return a, err
}

func deviceQuestion(name string, qtype, class uint16) *dns.Msg {
	q := new(dns.Msg)
	q.SetQuestion(name, qtype)
	q.Question[0].Qclass, q.Id = class, 0
	q.SetEdns0(1232, false)
	return q
}

// refusalOf returns the text of dev-docs/device-agent.md 5.8 in m, or "".
func refusalOf(m *dns.Msg) deviceproto.Refusal {
	if opt := m.IsEdns0(); opt != nil {
		for _, o := range opt.Option {
			if e, ok := o.(*dns.EDNS0_EDE); ok {
				r, _ := deviceproto.ParseRefusal(m.Rcode, e.InfoCode, e.ExtraText)
				return r
			}
		}
	}
	return ""
}

func bearer(wire string) string { return "Bearer " + wire }

// Every row of the table of dev-docs/device-agent.md 5.6, over three versions of HTTP.
func TestDevicesOverHTTPS(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	phone, path := devicetest.New(t, "phone", "default/roaming", devicecred.FormPath)
	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	unknownPath, _ := devicecred.Generate(devicecred.FormPath)
	const (
		notFound  = http.StatusNotFound
		forbidden = http.StatusForbidden
	)
	type want struct {
		status int
		device string // name of the verified device, "" for an anonymous client
		id     string // client ID
		text   deviceproto.Refusal
	}
	anonymous := want{status: 200}
	cases := []struct {
		name, path     string
		authorization  []string
		off, allow, no want // with DevicesOff, DevicesAllow and DevicesOnly
	}{
		{"nothing", "", nil, anonymous, anonymous, want{status: forbidden}},
		{"a login of somebody else", "", []string{"Basic a2RkXzpr"}, anonymous, anonymous, want{status: forbidden}},
		{"another bearer token", "", []string{"Bearer abc"}, anonymous, anonymous, want{status: forbidden}},
		{"client ID", "/tv", nil, want{status: 200, id: "tv"}, want{status: 200, id: "tv"}, want{status: forbidden}},
		{"header", "", []string{bearer(header)}, anonymous, want{status: 200, device: "laptop"}, want{status: 200, device: "laptop"}},
		{"header, scheme in lower case", "", []string{"bearer " + header}, anonymous, want{status: 200, device: "laptop"}, want{status: 200, device: "laptop"}},
		{"path", "/" + path, nil, want{status: notFound}, want{status: 200, device: "phone"}, want{status: 200, device: "phone"}},
		{"path in upper case", "/" + strings.ToUpper(path), nil, want{status: notFound}, want{status: 200, device: "phone"}, want{status: 200, device: "phone"}},
		{"header and path", "/" + path, []string{bearer(header)}, want{status: notFound}, want{status: 200, device: "laptop"}, want{status: 200, device: "laptop"}},
		{"header and a broken path", "/" + path[:30], []string{bearer(header)}, want{status: notFound}, want{status: 200, device: "laptop"}, want{status: 200, device: "laptop"}},
		{"header and client ID", "/tv", []string{bearer(header)}, want{status: 200, id: "tv"}, want{status: 200, device: "laptop"}, want{status: 200, device: "laptop"}},
		{"path and the header of somebody else", "/" + path, []string{"Basic a2RkXzpr"}, want{status: notFound}, want{status: 200, device: "phone"}, want{status: 200, device: "phone"}},
		{"unknown header", "", []string{bearer(unknown)}, anonymous, want{status: 200, text: deviceproto.RefusalUnknown}, want{status: 200, text: deviceproto.RefusalUnknown}},
		{"unknown path", "/" + unknownPath, nil, want{status: notFound}, want{status: 200, text: deviceproto.RefusalUnknown}, want{status: 200, text: deviceproto.RefusalUnknown}},
		{"unknown header and a valid path", "/" + path, []string{bearer(unknown)}, want{status: notFound}, want{status: 200, text: deviceproto.RefusalUnknown}, want{status: 200, text: deviceproto.RefusalUnknown}},
		{"broken header", "", []string{bearer(header[:59])}, anonymous, want{status: forbidden}, want{status: forbidden}},
		{"broken header and a valid path", "/" + path, []string{bearer("kdd_")}, want{status: notFound}, want{status: forbidden}, want{status: forbidden}},
		{"two headers", "", []string{bearer(header), bearer(header)}, anonymous, want{status: forbidden}, want{status: forbidden}},
		{"enrollment token", "", []string{bearer("kde_" + header[4:])}, anonymous, want{status: forbidden}, want{status: forbidden}},
		{"path credential in the header", "", []string{bearer(path)}, anonymous, anonymous, want{status: forbidden}},
		{"broken path", "/" + path[:30], nil, want{status: notFound}, want{status: forbidden}, want{status: forbidden}},
		{"broken path that is no label", "/" + path + "_", nil, want{status: notFound}, want{status: forbidden}, want{status: forbidden}},
		{"path credential with a tail", "/" + path + "/x", nil, want{status: notFound}, want{status: forbidden}, want{status: forbidden}},
		{"escaped path credential", "/%6b" + path[1:], nil, want{status: notFound}, want{status: notFound}, want{status: notFound}},
		{"two components", "/a/b", nil, want{status: notFound}, want{status: notFound}, want{status: notFound}},
		{"slash", "/", nil, want{status: notFound}, want{status: notFound}, want{status: notFound}},
	}
	for _, mode := range []DeviceMode{DevicesOff, DevicesAllow, DevicesOnly} {
		t.Run(mode.String(), func(t *testing.T) {
			p := newDevicePath(laptop, phone)
			f := p.start(t, fixtureOpts{specs: []Spec{{Protocol: ProtoDoH, Devices: mode, ClientIDs: true}, {Protocol: ProtoDoH3, Devices: mode, ClientIDs: true}}})
			for version, client := range deviceClients(t, f) {
				for _, tc := range cases {
					w := map[DeviceMode]want{DevicesOff: tc.off, DevicesAllow: tc.allow, DevicesOnly: tc.no}[mode]
					for _, method := range []string{http.MethodPost, http.MethodGet} {
						before := p.count()
						got := ask(t, client, method, f.base(version)+DefaultDoHPath+tc.path, deviceQuestion("example.com.", dns.TypeA, dns.ClassINET), tc.authorization...)
						where := version + " " + method + " " + tc.name
						if got.status != w.status {
							t.Errorf("%s: HTTP %d, want %d", where, got.status, w.status)
							continue
						}
						if got.status != http.StatusOK {
							if p.count() != before {
								t.Errorf("%s: a request with HTTP %d reached the pipeline", where, got.status)
							}
							if (got.status == forbidden || mode == DevicesOnly) && len(got.body) != 0 {
								t.Errorf("%s: the refusal has a body: %q", where, got.body)
							}
							continue
						}
						c := p.last(t)
						tag := ""
						switch {
						case w.device != "":
							if !c.Device.Verified() || c.Device.Identity.Name != w.device || len(c.GroupIDs) != 1 || c.GroupIDs[0] != "default/roaming" || got.msg.Rcode != dns.RcodeSuccess {
								t.Errorf("%s: client %+v, %v", where, c, got.msg)
							} else {
								tag = c.Device.Identity.ConfigTag
							}
						case w.text != "":
							if c.Device == nil || c.Device.Verified() || refusalOf(got.msg) != w.text || c.GroupIDs != nil {
								t.Errorf("%s: client %+v, %v", where, c, got.msg)
							}
						default:
							if c.Device != nil || c.ClientID != w.id || len(c.GroupIDs) != 1 || c.GroupIDs[0] != "default/host" || got.msg.Rcode != dns.RcodeSuccess {
								t.Errorf("%s: client %+v, %v", where, c, got.msg)
							}
						}
						if h := got.header.Get(deviceproto.HeaderConfig); h != tag || len(tag) != 16 && w.device != "" {
							t.Errorf("%s: %s %q, want %q", where, deviceproto.HeaderConfig, h, tag)
						}
					}
				}
			}
		})
	}
}

// An unknown ID, a wrong secret and a wrong form have the same answer, headers
// included (dev-docs/device-agent.md 3.1).
func TestUnknownDeviceAnswersAreEqual(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	disabled, disabledHeader := devicetest.New(t, "disabled", "default/roaming", devicecred.FormHeader)
	disabled.Spec.State = devicev1.StateDisabled
	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	p := newDevicePath(laptop, disabled)
	f := p.start(t, fixtureOpts{specs: []Spec{{Protocol: ProtoDoH, Devices: DevicesOnly}, {Protocol: ProtoDoH3, Devices: DevicesOnly}}})
	wrongSecret := func(wire string) string { return wire[:17] + unknown[17:] }
	for version, client := range deviceClients(t, f) {
		var first httpAnswer
		for i, credential := range []string{unknown, wrongSecret(header), wrongSecret(disabledHeader)} {
			got := ask(t, client, http.MethodPost, f.base(version)+DefaultDoHPath, deviceQuestion("example.com.", dns.TypeA, dns.ClassINET), bearer(credential))
			got.header.Del("Date")
			if refusalOf(got.msg) != deviceproto.RefusalUnknown {
				t.Fatalf("%s: %v", version, got.msg)
			}
			if i == 0 {
				first = got
			} else if !bytes.Equal(got.body, first.body) || !equalHeaders(got.header, first.header) {
				t.Errorf("%s: credential %d has another answer: %v %x, first %v %x", version, i, got.header, got.body, first.header, first.body)
			}
		}
		if got := ask(t, client, http.MethodPost, f.base(version)+DefaultDoHPath, deviceQuestion("example.com.", dns.TypeA, dns.ClassINET), bearer(disabledHeader)); refusalOf(got.msg) != deviceproto.RefusalDisabled {
			t.Errorf("%s: the holder of a disabled credential is told %q", version, refusalOf(got.msg))
		}
	}
}

func equalHeaders(a, b http.Header) bool {
	var x, y bytes.Buffer
	_, _ = a.Write(&x), b.Write(&y)
	return x.String() == y.String()
}

// A stranger learns nothing from the built-in names, and only a verified device gets
// the third word of the health text (dev-docs/device-agent.md 5.7).
func TestBuiltInNamesOfDevices(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	p := newDevicePath(laptop)
	f := p.start(t, fixtureOpts{specs: []Spec{{Protocol: ProtoDoH, Devices: DevicesAllow}, {Protocol: ProtoDoH3, Devices: DevicesAllow}}})
	health := deviceQuestion(deviceproto.HealthName, dns.TypeTXT, dns.ClassINET)
	text := func(m *dns.Msg) string {
		if len(m.Answer) != 1 {
			return ""
		}
		return strings.Join(m.Answer[0].(*dns.TXT).Txt, "|")
	}
	for version, client := range deviceClients(t, f) {
		url := f.base(version) + DefaultDoHPath
		for _, q := range []*dns.Msg{health, deviceQuestion("version.bind.", dns.TypeTXT, dns.ClassCHAOS), deviceQuestion("id.server.", dns.TypeTXT, dns.ClassCHAOS), deviceQuestion("example.com.", dns.TypeANY, dns.ClassINET)} {
			if got := ask(t, client, http.MethodPost, url, q, bearer(unknown)); refusalOf(got.msg) != deviceproto.RefusalUnknown || len(got.msg.Answer) != 0 {
				t.Errorf("%s: %s for an unknown credential: %v", version, q.Question[0].Name, got.msg)
			}
		}
		if got := text(ask(t, client, http.MethodPost, url, deviceQuestion("version.bind.", dns.TypeTXT, dns.ClassCHAOS), bearer(header)).msg); got != "kudurru 1.2.3" {
			t.Errorf("%s: version for a device %q", version, got)
		}
		if got := text(ask(t, client, http.MethodPost, url, health).msg); got != "node-a 0" {
			t.Errorf("%s: anonymous health text %q", version, got)
		}
		if got := text(ask(t, client, http.MethodPost, url, health, bearer(header)).msg); got != "node-a 0 device" {
			t.Errorf("%s: health text of a device %q", version, got)
		}
	}
}

// A revocation refuses the first query after its publication, also on a connection
// that is open (dev-docs/device-agent.md 6.2).
func TestDeviceRevokedOnAnOpenConnection(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	p := newDevicePath(laptop)
	f := p.start(t, fixtureOpts{specs: []Spec{{Protocol: ProtoDoH, Devices: DevicesOnly}, {Protocol: ProtoDoH3, Devices: DevicesOnly}}})
	reused := false
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }})
	q := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET)
	for version, client := range deviceClients(t, f) {
		p.set(laptop)
		if got, err := tryAsk(ctx, client, http.MethodPost, f.base(version)+DefaultDoHPath, q, bearer(header)); err != nil || got.msg.Rcode != dns.RcodeSuccess {
			t.Fatalf("%s: %+v, %v", version, got, err)
		}
		p.set()
		got, err := tryAsk(ctx, client, http.MethodPost, f.base(version)+DefaultDoHPath, q, bearer(header))
		if err != nil || refusalOf(got.msg) != deviceproto.RefusalUnknown || got.header.Get(deviceproto.HeaderConfig) != "" {
			t.Fatalf("%s after the revocation: %+v, %v", version, got, err)
		}
		if !reused && version != "HTTP/3" { // http3.Transport has no such trace
			t.Errorf("%s: the second query opened a connection", version)
		}
	}
}

// Many refused credentials get no answer after a while; a valid device on the same
// address does not notice (dev-docs/device-agent.md 6.3).
func TestFloodOfRefusedCredentials(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	p := newDevicePath(laptop)
	f := p.start(t, fixtureOpts{specs: []Spec{{Protocol: ProtoDoH, Devices: DevicesOnly}}})
	url := f.base("HTTP/2") + DefaultDoHPath
	q := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET)
	stop := make(chan struct{})
	var flood sync.WaitGroup
	var refused, dropped atomic.Int64
	for range 4 {
		client := dohClient(t, f, true)
		flood.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				unknown, _ := devicecred.Generate(devicecred.FormHeader)
				if got, err := tryAsk(t.Context(), client, http.MethodPost, url, q, bearer(unknown)); err != nil {
					dropped.Add(1)
				} else if refusalOf(got.msg) == deviceproto.RefusalUnknown {
					refused.Add(1)
				}
			}
		})
	}
	device := dohClient(t, f, true)
	var slowest time.Duration
	for i := 0; i < 200 || dropped.Load() < 100; i++ {
		start := time.Now()
		if got := ask(t, device, http.MethodPost, url, q, bearer(header)); got.msg.Rcode != dns.RcodeSuccess {
			t.Fatalf("query %d of the valid device: %v", i, got.msg)
		}
		slowest = max(slowest, time.Since(start))
	}
	close(stop)
	flood.Wait()
	if refused.Load() > devicegate.FailuresPerMinute {
		t.Errorf("%d refusals were answered, want at most %d", refused.Load(), devicegate.FailuresPerMinute)
	}
	if slowest > 2*time.Second {
		t.Errorf("a query of the valid device took %v", slowest)
	}
	t.Logf("%d refused, %d dropped, slowest valid query %v", refused.Load(), dropped.Load(), slowest)
}

// A connection of a listener for devices only ends when nobody shows a valid
// credential in time (dev-docs/device-agent.md 7.1).
func TestCredentialDeadline(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	p := newDevicePath(laptop)
	const timeout = 400 * time.Millisecond
	fallback := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Proof") != "" {
			devicecred.MarkConn(r.Context())
		}
	})
	specs := func(mode DeviceMode) []Spec {
		return []Spec{{Protocol: ProtoDoH, Devices: mode, Fallback: fallback}, {Protocol: ProtoDoH3, Devices: mode, Fallback: fallback}}
	}
	limits := Limits{CredentialTimeout: timeout, IdleTimeout: time.Minute, QUICIdleTimeout: time.Minute}
	only, allow := p.start(t, fixtureOpts{specs: specs(DevicesOnly), limits: limits}), p.start(t, fixtureOpts{specs: specs(DevicesAllow), limits: limits})
	q := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET)

	// closedAfter shows what do needs on one connection and reports whether the
	// server closed it.
	overTCP := func(f *fixture, do func(*http.Client) error) bool {
		closed := make(chan struct{})
		tr := &http.Transport{TLSClientConfig: (&tlsPool{f.cert}).client(), ForceAttemptHTTP2: true, IdleConnTimeout: time.Minute, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			return &watchedConn{Conn: c, closed: closed}, err
		}}
		defer tr.CloseIdleConnections()
		if err := do(&http.Client{Transport: tr, Timeout: 5 * time.Second}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-closed:
			return true
		case <-time.After(3 * timeout):
			return false
		}
	}
	overQUIC := func(f *fixture, do func(*http.Client) error) bool {
		conn, err := quic.DialAddr(t.Context(), f.addr(ProtoDoH3), (&tlsPool{f.cert}).client("h3"), &quic.Config{MaxIdleTimeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		defer closeQUIC(conn)
		tr := &http3.Transport{Dial: func(context.Context, string, *tls.Config, *quic.Config) (*quic.Conn, error) { return conn, nil }, TLSClientConfig: (&tlsPool{f.cert}).client("h3")}
		if err := do(&http.Client{Transport: tr, Timeout: 5 * time.Second}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-conn.Context().Done():
			var app *quic.ApplicationError
			if !errors.As(context.Cause(conn.Context()), &app) || app.ErrorCode != quic.ApplicationErrorCode(http3.ErrCodeNoError) {
				t.Errorf("closed with %v", context.Cause(conn.Context()))
			}
			return true
		case <-time.After(3 * timeout):
			return false
		}
	}
	for name, tc := range map[string]struct {
		f      *fixture
		header map[string]string
		path   string
		closed bool
	}{
		"nothing shown":        {only, nil, DefaultDoHPath, true},
		"unknown credential":   {only, map[string]string{"Authorization": bearer(unknown)}, DefaultDoHPath, true},
		"valid credential":     {only, map[string]string{"Authorization": bearer(header)}, DefaultDoHPath, false},
		"fallback, no proof":   {only, nil, "/kudurru-agent/v1/hello", true},
		"fallback, with proof": {only, map[string]string{"X-Proof": "1"}, "/kudurru-agent/v1/hello", false},
		"devices: allow":       {allow, nil, DefaultDoHPath, false},
	} {
		request := func(base string) func(*http.Client) error {
			return func(c *http.Client) error {
				wire, err := q.Copy().Pack() // parallel subtests share q
				if err != nil {
					return err
				}
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, base+tc.path, bytes.NewReader(wire))
				req.Header.Set("Content-Type", dohMIME)
				for k, v := range tc.header {
					req.Header.Set(k, v)
				}
				resp, err := c.Do(req)
				if err != nil {
					return err
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				return resp.Body.Close()
			}
		}
		t.Run(name, func(t *testing.T) {
			t.Run("TCP", func(t *testing.T) {
				t.Parallel()
				if got := overTCP(tc.f, request(tc.f.base("HTTP/2"))); got != tc.closed {
					t.Errorf("closed %v, want %v", got, tc.closed)
				}
			})
			t.Run("QUIC", func(t *testing.T) {
				t.Parallel()
				if got := overQUIC(tc.f, request(tc.f.base("HTTP/3"))); got != tc.closed {
					t.Errorf("closed %v, want %v", got, tc.closed)
				}
			})
		})
	}
}

// watchedConn reports the end of what the server sends.
type watchedConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *watchedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil && !errors.Is(err, net.ErrClosed) {
		c.once.Do(func() { close(c.closed) })
	}
	return n, err
}

// The timer of a connection that ended does not keep it alive.
func TestCredentialDeadlineStopsWithTheConnection(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	u := &unprovenConn{Conn: a, timeout: time.Hour}
	ctx := connContext(t.Context(), u)
	if ctx == t.Context() || u.timer == nil {
		t.Fatal("no timer")
	}
	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
	if u.timer.Stop() {
		t.Fatal("the timer of a closed connection runs")
	}
	closed := &unprovenConn{Conn: a, timeout: time.Hour, closed: true}
	if connContext(t.Context(), closed); closed.timer != nil {
		t.Fatal("a closed connection got a timer")
	}
	if connContext(t.Context(), b) != t.Context() {
		t.Fatal("a connection of another listener got a state")
	}
}

// The connection limit makes further connections wait.
func TestHTTPMaxConns(t *testing.T) {
	f := startFixture(t, fixtureOpts{specs: []Spec{{Protocol: ProtoDoH}}, stages: []pipeline.Stage{localAnswer{}}, limits: Limits{HTTPMaxConns: 1, IdleTimeout: time.Minute}})
	first, err := tls.Dial("tcp", f.addr(ProtoDoH), (&tlsPool{f.cert}).client("h2"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		c, err := tls.Dial("tcp", f.addr(ProtoDoH), (&tlsPool{f.cert}).client("h2"))
		if err == nil {
			err = c.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("a second connection was served: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	_ = first.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second connection still waits")
	}
}

// A stranger who holds every connection open keeps no device out, and a device that is
// connected stays (dev-docs/device-agent.md 7.1).
func TestStrangersMakeRoom(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	const places = 4
	f := newDevicePath(laptop).start(t, fixtureOpts{
		specs:  []Spec{{Protocol: ProtoDoH, Devices: DevicesOnly}, {Protocol: ProtoDoH3, Devices: DevicesOnly}},
		limits: Limits{HTTPMaxConns: places, QUICMaxConns: places, CredentialTimeout: time.Minute, IdleTimeout: time.Minute, QUICIdleTimeout: time.Minute},
	})
	ask := func(c *http.Client, proto string) error {
		wire, err := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET).Pack()
		if err != nil {
			return err
		}
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, f.base(proto)+DefaultDoHPath, bytes.NewReader(wire))
		req.Header.Set("Content-Type", dohMIME)
		req.Header.Set("Authorization", bearer(header))
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		return resp.Body.Close()
	}
	type client struct {
		http  *http.Client
		dials *atomic.Int64
	}
	for proto, tc := range map[string]struct {
		device   func() client
		stranger func() <-chan struct{} // closed when the server closes the connection
	}{
		"HTTP/2": {func() client {
			var dials atomic.Int64
			tr := &http.Transport{TLSClientConfig: (&tlsPool{f.cert}).client(), ForceAttemptHTTP2: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials.Add(1)
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}}
			t.Cleanup(tr.CloseIdleConnections)
			return client{&http.Client{Transport: tr, Timeout: 5 * time.Second}, &dials}
		}, func() <-chan struct{} {
			// After its handshake no timeout of the server ends it before the test does.
			c, err := tls.Dial("tcp", f.addr(ProtoDoH), (&tlsPool{f.cert}).client("h2")) //nolint:noctx // stays open for the test
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			gone := make(chan struct{})
			go func() { _, _ = io.Copy(io.Discard, c); close(gone) }()
			return gone
		}},
		"HTTP/3": {func() client {
			var dials atomic.Int64
			tr := &http3.Transport{TLSClientConfig: (&tlsPool{f.cert}).client("h3"), Dial: func(ctx context.Context, addr string, tc *tls.Config, qc *quic.Config) (*quic.Conn, error) {
				dials.Add(1)
				return quic.DialAddrEarly(ctx, addr, tc, qc)
			}}
			t.Cleanup(func() { _ = tr.Close() })
			return client{&http.Client{Transport: tr, Timeout: 5 * time.Second}, &dials}
		}, func() <-chan struct{} {
			c, err := quic.DialAddr(t.Context(), f.addr(ProtoDoH3), (&tlsPool{f.cert}).client("h3"), &quic.Config{MaxIdleTimeout: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeQUIC(c) })
			return c.Context().Done()
		}},
	} {
		t.Run(proto, func(t *testing.T) {
			first := tc.device()
			if err := ask(first.http, proto); err != nil {
				t.Fatal(err)
			}
			strangers := make([]<-chan struct{}, 0, places-1)
			for range places - 1 {
				strangers = append(strangers, tc.stranger())
				time.Sleep(50 * time.Millisecond) // so that the first one is the oldest
			}
			if err := ask(tc.device().http, proto); err != nil {
				t.Fatalf("strangers hold every place, and a device does not get in: %v", err)
			}
			select {
			case <-strangers[0]:
			case <-time.After(5 * time.Second):
				t.Error("the oldest stranger is still there")
			}
			for i, gone := range strangers[1:] {
				select {
				case <-gone:
					t.Errorf("stranger %d had to go too", i+1)
				default:
				}
			}
			for range 2 * places {
				tc.stranger()
			}
			if err := ask(first.http, proto); err != nil || first.dials.Load() != 1 {
				t.Errorf("the connected device lost its connection: %d dials, %v", first.dials.Load(), err)
			}
		})
	}
}

// When devices hold every place, a further TCP connection waits, also for the end of the
// listener.
func TestRoomOfDevices(t *testing.T) {
	r := newRoom(1)
	ctx, state := devicecred.NewConn(t.Context())
	if !r.enter(nil) {
		t.Fatal("no place in an empty room")
	}
	forget := r.watch(state, func() { t.Error("a device was dropped") })
	devicecred.MarkConn(ctx)
	if r.enter(nil) {
		t.Error("a second place in a room with one")
	}
	done := make(chan struct{})
	entered := make(chan bool, 1)
	go func() { entered <- r.enter(done) }()
	close(done)
	if <-entered {
		t.Error("entered a full room")
	}
	forget()
	r.leave()
	if !r.enter(nil) {
		t.Error("the place did not come back")
	}
	if none := newRoom(0); !none.enter(nil) {
		t.Error("a room without a limit is full")
	} else {
		none.leave()
	}
}

// A listener with devices accepts no early data on TCP or QUIC
// (dev-docs/device-agent.md 7.1).
func TestDevicesRefuseEarlyData(t *testing.T) {
	for _, mode := range []DeviceMode{DevicesOff, DevicesAllow, DevicesOnly} {
		p := newDevicePath()
		f := p.start(t, fixtureOpts{specs: []Spec{{Protocol: ProtoDoH, Devices: mode}, {Protocol: ProtoDoH3, Devices: mode}}})

		tcp := (&tlsPool{f.cert}).client("h2")
		cache := &ticketCache{got: make(chan *tls.ClientSessionState, 8)}
		tcp.ClientSessionCache = cache
		conn, err := tls.Dial("tcp", f.addr(ProtoDoH), tcp)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Read(make([]byte, 1)) // the ticket comes before the first frame
		_ = conn.Close()
		if _, state, err := cache.wait(t).ResumptionState(); err != nil || state.EarlyData {
			t.Errorf("%v: the ticket of TCP allows early data (%v)", mode, err)
		}

		udp := (&tlsPool{f.cert}).client("h3")
		udpCache := &ticketCache{got: make(chan *tls.ClientSessionState, 8)}
		udp.ClientSessionCache = udpCache
		first, err := quic.DialAddr(t.Context(), f.addr(ProtoDoH3), udp, &quic.Config{})
		if err != nil {
			t.Fatal(err)
		}
		udpCache.wait(t)
		closeQUIC(first)
		second, err := quic.DialAddrEarly(t.Context(), f.addr(ProtoDoH3), udp, &quic.Config{})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-second.HandshakeComplete():
		case <-time.After(5 * time.Second):
			t.Fatal("no handshake")
		}
		state := second.ConnectionState()
		if !state.TLS.DidResume || state.Used0RTT != (mode == DevicesOff) {
			t.Errorf("%v: resumed %v, early data %v", mode, state.TLS.DidResume, state.Used0RTT)
		}
		closeQUIC(second)
	}
}

type ticketCache struct {
	mu   sync.Mutex
	last *tls.ClientSessionState
	got  chan *tls.ClientSessionState
}

func (c *ticketCache) Get(string) (*tls.ClientSessionState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.last != nil
}

func (c *ticketCache) Put(_ string, s *tls.ClientSessionState) {
	if s == nil {
		return
	}
	c.mu.Lock()
	c.last = s
	c.mu.Unlock()
	select {
	case c.got <- s:
	default:
	}
}

func (c *ticketCache) wait(t *testing.T) *tls.ClientSessionState {
	t.Helper()
	select {
	case s := <-c.got:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no session ticket")
		return nil
	}
}

// Requests outside the DNS path go to the fallback handler unchanged, and none below
// it does, because it could hold a credential. The certificate comes from the function
// of the listener.
func TestDevicesListenerFallbackAndCertificate(t *testing.T) {
	pair, err := testcert.Write(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := tls.X509KeyPair(pair.CertPEM, pair.KeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	var handshakes atomic.Int64
	certificates := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		handshakes.Add(1)
		return &certificate, nil
	}
	var mu sync.Mutex
	var paths []string
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.EscapedPath()+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusTeapot)
	})
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	address := alternativeAddress(t)
	f := newDevicePath(laptop).start(t, fixtureOpts{cert: pair, specs: []Spec{
		{Protocol: ProtoDoH, Address: address, Devices: DevicesOnly, Certificates: certificates, Fallback: fallback},
		{Protocol: ProtoDoH3, Address: address, Devices: DevicesOnly, Certificates: certificates, Fallback: fallback},
	}})
	for version, client := range deviceClients(t, f) {
		handshakes.Store(0)
		q := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET)
		got := ask(t, client, http.MethodPost, f.base(version)+DefaultDoHPath, q, bearer(header))
		if got.msg == nil || got.msg.Rcode != dns.RcodeSuccess || got.header.Get("Alt-Svc") != "" || handshakes.Load() == 0 {
			t.Errorf("%s: %+v after %d handshakes", version, got, handshakes.Load())
		}
		mu.Lock()
		paths = nil
		mu.Unlock()
		for _, path := range []string{"/kudurru-agent/v1/hello", "/", "/dns-queryx", "/kudurru-agent/v1/a%2Fb"} {
			if got := ask(t, client, http.MethodPost, f.base(version)+path, q, "Bearer something"); got.status != http.StatusTeapot {
				t.Errorf("%s: %s: HTTP %d", version, path, got.status)
			}
		}
		for _, path := range []string{"/", "/a/b", "/kdd%2dp3xw6rbn2kfa-qcayfa4eqwdipcejrkfyzdmor6ijdeut", "/kudurru-agent/v1/hello"} {
			if got := ask(t, client, http.MethodPost, f.base(version)+DefaultDoHPath+path, q); got.status != http.StatusNotFound || len(got.body) != 0 {
				t.Errorf("%s: %s: HTTP %d %q", version, path, got.status, got.body)
			}
		}
		mu.Lock()
		if got := strings.Join(paths, "\n"); got != "POST /kudurru-agent/v1/hello Bearer something\nPOST / Bearer something\nPOST /dns-queryx Bearer something\nPOST /kudurru-agent/v1/a%2Fb Bearer something" {
			t.Errorf("%s: the fallback saw %s", version, got)
		}
		mu.Unlock()
	}
}

// safeBuffer is a log that many goroutines write.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// Nothing of a secret, valid or not, reaches a log at the most detailed level.
func TestDeviceSecretsAreNotLogged(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	phone, path := devicetest.New(t, "phone", "default/roaming", devicecred.FormPath)
	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	unknownPath, _ := devicecred.Generate(devicecred.FormPath)
	var log safeBuffer
	logger := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug - 4}))
	for _, mode := range []DeviceMode{DevicesOff, DevicesAllow, DevicesOnly} {
		p := newDevicePath(laptop, phone)
		f := p.start(t, fixtureOpts{logger: logger, proxy: mustPolicy(t, []string{"127.0.0.2/32"}, proxySecret), specs: []Spec{
			{Protocol: ProtoDoH, Devices: mode, ClientIDs: true}, {Protocol: ProtoDoH3, Devices: mode, ClientIDs: true}, {Protocol: ProtoUDP}, {Protocol: ProtoTCP},
		}})
		q := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET)
		for version, client := range deviceClients(t, f) {
			for _, method := range []string{http.MethodPost, http.MethodGet} {
				for _, v := range []string{header, unknown, header[:50], header + "x"} {
					ask(t, client, method, f.base(version)+DefaultDoHPath, q, bearer(v))
				}
				for _, v := range []string{path, unknownPath, path[:40], path + "x", path + "/x"} {
					ask(t, client, method, f.base(version)+DefaultDoHPath+"/"+v, q)
				}
			}
		}
		wire, _ := q.Pack()
		for _, tlv := range [][]byte{
			proxyproto.AppendTLV(nil, proxyproto.TLVTypeDevice, []byte(header)), // no secret
			proxyproto.AppendTLV(secretTLV(proxySecret), proxyproto.TLVTypeDevice, []byte(header[:50])),
			proxyproto.AppendTLV(secretTLV(proxySecret), proxyproto.TLVTypeDevice, []byte(unknown)),
			proxyproto.AppendTLV(secretTLV(proxySecret), proxyproto.TLVTypeClientID, []byte(unknownPath)),
		} {
			_, _ = udpFrom(t, "127.0.0.2", f.addr(ProtoUDP), append(ppHeader(t, proxyproto.TransportDatagram, f.addr(ProtoUDP), tlv), wire...), 200*time.Millisecond)
			_, _ = tcpFrom(t, "127.0.0.2", f.addr(ProtoTCP), ppHeader(t, proxyproto.TransportStream, f.addr(ProtoTCP), tlv), wire, nil)
		}
	}
	text := log.String()
	if !strings.Contains(text, "handling request") {
		t.Fatal("the logger of the HTTP/3 library was not captured")
	}
	for name, wire := range map[string]string{"header": header, "path": path, "unknown header": unknown, "unknown path": unknownPath} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(wire[17:25])) {
			t.Errorf("the log contains the secret of the %s credential", name)
		}
	}
	if strings.Contains(text, "uri=") {
		t.Error("the log contains request URIs")
	}
}

// A dnsdist edge hands the credential on in a TLV. Each query of a stream is verified
// and charged on its own (dev-docs/device-agent.md 5.13).
func TestDevicesThroughAnEdge(t *testing.T) {
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	phone, path := devicetest.New(t, "phone", "default/roaming", devicecred.FormPath)
	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	p := newDevicePath(laptop, phone)
	p.gate = devicegate.New(devicegate.Options{QPS: 1, Burst: 3})
	f := p.start(t, fixtureOpts{proxy: mustPolicy(t, []string{"127.0.0.2/32"}, proxySecret), specs: []Spec{{Protocol: ProtoUDP}, {Protocol: ProtoTCP}}})
	health, _ := deviceQuestion(deviceproto.HealthName, dns.TypeTXT, dns.ClassINET).Pack()
	device := func(typ uint8, v string) []byte {
		return proxyproto.AppendTLV(secretTLV(proxySecret), typ, []byte(v))
	}
	for name, tc := range map[string]struct {
		tlvs []byte
		want string
		text deviceproto.Refusal
	}{
		"nothing": {secretTLV(proxySecret), "node-a 0", ""},
		"header":  {device(proxyproto.TLVTypeDevice, header), "node-a 0 device", ""},
		"path":    {device(proxyproto.TLVTypeClientID, path), "node-a 0 device", ""},
		"unknown": {device(proxyproto.TLVTypeDevice, unknown), "", deviceproto.RefusalUnknown},
		"broken":  {device(proxyproto.TLVTypeClientID, path[:40]), "", deviceproto.RefusalUnknown},
	} {
		udp, err := udpFrom(t, "127.0.0.2", f.addr(ProtoUDP), append(ppHeader(t, proxyproto.TransportDatagram, f.addr(ProtoUDP), tc.tlvs), health...), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		tcp, err := tcpFrom(t, "127.0.0.2", f.addr(ProtoTCP), ppHeader(t, proxyproto.TransportStream, f.addr(ProtoTCP), tc.tlvs), health, nil)
		if err != nil {
			t.Fatal(err)
		}
		for transport, m := range map[string]*dns.Msg{"UDP": udp, "TCP": tcp} {
			text := ""
			if len(m.Answer) == 1 {
				text = m.Answer[0].(*dns.TXT).Txt[0]
			}
			if text != tc.want || refusalOf(m) != tc.text {
				t.Errorf("%s over %s: text %q, refusal %q", name, transport, text, refusalOf(m))
			}
		}
	}

	// Four queries in one stream: the burst of three, then a refusal.
	conn, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}}).DialContext(t.Context(), "tcp", f.addr(ProtoTCP))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write(ppHeader(t, proxyproto.TransportStream, f.addr(ProtoTCP), device(proxyproto.TLVTypeDevice, header))); err != nil {
		t.Fatal(err)
	}
	c := &dns.Conn{Conn: conn}
	limited := 0
	for range 4 {
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if err := c.WriteMsg(deviceQuestion("example.com.", dns.TypeA, dns.ClassINET)); err != nil {
			t.Fatal(err)
		}
		m, err := c.ReadMsg()
		if err != nil {
			t.Fatal(err)
		}
		if refusalOf(m) == deviceproto.RefusalRateLimited {
			limited++
		}
	}
	if limited != 1 {
		t.Errorf("%d of 4 queries were over the limit, want 1", limited)
	}
}

// A server name is sent in clear text, so a credential in it is nothing: neither a
// device nor a client ID (dev-docs/device-agent.md 5.14).
func TestDeviceShapedServerNameIsIgnored(t *testing.T) {
	phone, path := devicetest.New(t, "phone", "default/roaming", devicecred.FormPath)
	cert, err := testcert.Write(t.TempDir(), "", "*.dot.example.com")
	if err != nil {
		t.Fatal(err)
	}
	p := newDevicePath(phone)
	f := p.start(t, fixtureOpts{cert: cert, specs: []Spec{{Protocol: ProtoDoT, ClientIDDomain: "dot.example.com"}, {Protocol: ProtoDoQ, ClientIDDomain: "dot.example.com"}}})
	config := &tls.Config{RootCAs: cert.Pool, ServerName: path + ".dot.example.com", MinVersion: tls.VersionTLS12}
	q := deviceQuestion("example.com.", dns.TypeA, dns.ClassINET)
	check := func(name string, m *dns.Msg, err error) {
		if c := p.last(t); err != nil || m.Rcode != dns.RcodeSuccess || c.Device != nil || c.ClientID != "" || c.GroupIDs[0] != "default/host" {
			t.Errorf("%s: %+v, %v, %v", name, c, m, err)
		}
	}
	m, _, err := (&dns.Client{Net: "tcp-tls", TLSConfig: config, Timeout: 2 * time.Second}).ExchangeContext(t.Context(), q, f.addr(ProtoDoT))
	check("DoT", m, err)
	config = config.Clone()
	config.NextProtos = []string{"doq"}
	conn, err := quic.DialAddr(t.Context(), f.addr(ProtoDoQ), config, &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeQUIC(conn)
	m, err = doqExchange(conn, q)
	check("DoQ", m, err)
}
