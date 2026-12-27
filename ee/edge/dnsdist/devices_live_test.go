package dnsdist

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/quic-go/qlog"
	"github.com/quic-go/quic-go/qlogwriter"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/edge"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/devicegate"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/dnsserver"
	"github.com/robertherbaugh/kudurru/internal/dnsserver/proxyproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
	"github.com/robertherbaugh/kudurru/internal/querylog"
	"github.com/robertherbaugh/kudurru/internal/querylog/sinks/dnstap"
	"github.com/robertherbaugh/kudurru/internal/stages/authoritative"
	"github.com/robertherbaugh/kudurru/internal/stages/control"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
	"github.com/robertherbaugh/kudurru/internal/stages/ingress"
	logstage "github.com/robertherbaugh/kudurru/internal/stages/log"
	"github.com/robertherbaugh/kudurru/internal/zone"
)

// The answers of deviceBackend: the client a query was served as.
const (
	answerAnonymous = "192.0.2.1"
	answerDevice    = "192.0.2.2"
)

// bigAnswer begins the names whose answer does not fit into a datagram.
const bigAnswer = "big-"

// deviceBackend is a kudurru node as far as managed devices go: the real PROXYv2
// listener and the real stages ingress, identify and control in front of an answer that
// says who asked, with the real query log and dnstap listener behind them.
type deviceBackend struct {
	addr, dnstap string
	secret       string
	index        *policy.Index
	control      *control.Stage
	rows         *liveLog

	mu   sync.Mutex
	seen map[string][]pipeline.Client // by question name
}

func (b *deviceBackend) Index() *policy.Index { return b.index }

func (b *deviceBackend) Name() string { return "upstream" }

func (b *deviceBackend) Serve(req *pipeline.Request, _ pipeline.Next) (*pipeline.Response, error) {
	q := req.Question()
	b.mu.Lock()
	b.seen[q.Name] = append(b.seen[q.Name], req.Client)
	b.mu.Unlock()
	answer := answerAnonymous
	if req.Client.Device.Verified() {
		answer = answerDevice
	}
	r := pipeline.Reply(req, dns.RcodeSuccess, pipeline.StatusLocalRecord)
	if strings.HasPrefix(q.Name, bigAnswer) {
		// Too long for UDP, so dnsdist asks again over TCP.
		for range 20 {
			r.Msg.Answer = append(r.Msg.Answer, &dns.TXT{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 300}, Txt: []string{answer + strings.Repeat("x", 200)}})
		}
		return r, nil
	}
	r.Msg.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300}, A: net.ParseIP(answer)}}
	return r, nil
}

// Observe counts what control refused as well: nothing of it got to Serve.
func (b *deviceBackend) Observe(req *pipeline.Request, _ *pipeline.Response, _ error, _ time.Duration) {
	if req.Client.Device != nil && !req.Client.Device.Verified() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.seen[req.Question().Name] = append(b.seen[req.Question().Name], req.Client)
	}
}

// clients are the clients that asked for name, as the backend saw them.
func (b *deviceBackend) clients(name string) []pipeline.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]pipeline.Client(nil), b.seen[name]...)
}

func startDeviceBackend(t *testing.T, devices ...*devicev1.Device) *deviceBackend {
	t.Helper()
	credentials, err := edge.NewCredentials()
	if err != nil {
		t.Fatal(err)
	}
	b := &deviceBackend{addr: freePort(t), dnstap: freePort(t), secret: credentials.Password, rows: &liveLog{}, seen: map[string][]pipeline.Client{}}
	b.index = policy.Build(policy.Input{
		ClientGroups: []*v1alpha1.ClientGroup{{ObjectMeta: metav1.ObjectMeta{Name: "roaming", Namespace: "default"}}},
		Devices:      policy.DeviceSet{Enabled: true, Devices: devices},
	}, policy.Options{})

	async := querylog.NewAsyncWith(querylog.AsyncOptions{Sink: b.rows, BatchSize: 1, Interval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = async.Close(context.Background()) })
	dedup := querylog.NewDedupIndex(0, 0)
	async.SetDedup(dedup)
	tap, err := dnstap.Listen(dnstap.ListenOptions{Settings: config.DnstapListener{Address: "tcp:" + b.dnstap, AllowFrom: []string{"127.0.0.1"}, UnforwardedIdentities: []string{"edge-devices"}},
		Collector: async, Dedup: dedup, Node: "node-a", Metrics: dnstap.NewListenMetrics(nil), Self: func(id string) bool { return id == "node-a" }})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- tap.Serve(context.Background()) }()
	t.Cleanup(func() {
		_ = tap.Close()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})

	proxy, err := proxyproto.NewPolicy([]string{"127.0.0.1"}, []byte(b.secret))
	if err != nil {
		t.Fatal(err)
	}
	id := identify.New(b, nil)
	zones, err := zone.NewSnapshot(1, true)
	if err != nil {
		t.Fatal(err)
	}
	holder := new(zone.Holder)
	holder.Store(zones)
	b.control = control.New(control.Options{Identity: &control.Identity{NodeID: "node-a", Version: "1.2.3"}, Devices: devicegate.New(devicegate.Options{}), DeviceExempt: id.RateLimitExempt})
	chain := pipeline.MustNew(&ingress.Stage{NodeID: "node-a", Device: id.DeviceVerified}, id, b.control, authoritative.New(holder), b)
	chain.Observe(&logstage.Observer{Node: "node-a", Collector: async})
	chain.Observe(b)
	quiet := slog.New(slog.DiscardHandler)
	reg, err := dnsserver.NewRegistry(dnsserver.Options{Handler: &dnsserver.Handler{Chain: chain, Logger: quiet}, Logger: quiet, Proxy: proxy})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(dnsserver.Spec{Protocol: dnsserver.ProtoUDP, Address: b.addr}, dnsserver.Spec{Protocol: dnsserver.ProtoTCP, Address: b.addr}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- reg.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("backend: %v", err)
		}
	})
	return b
}

// deviceEdge is one running dnsdist with the rendered configuration.
type deviceEdge struct {
	do53, dot, doh, doh3 string
	h2                   *http.Client
	tls                  *tls.Config
	log                  func() string
}

// finWatch is a quic-go tracer that notices when the end of a stream leaves in an
// empty frame of its own. The pinned dnsdist does not answer such a request (evidence
// at quicAttempt in cmd/kudurru/serve_edge_client_id_live_test.go).
type finWatch struct{ alone atomic.Bool }

func (w *finWatch) tracer(context.Context, bool, quic.ConnectionID) qlogwriter.Trace { return w }
func (w *finWatch) AddProducer() qlogwriter.Recorder                                 { return w }
func (w *finWatch) SupportsSchemas(string) bool                                      { return false }
func (w *finWatch) Close() error                                                     { return nil }
func (w *finWatch) RecordEvent(e qlogwriter.Event) {
	if p, ok := e.(qlog.PacketSent); ok {
		for _, f := range p.Frames {
			if s, ok := f.Frame.(*qlog.StreamFrame); ok && s.Fin && s.Length == 0 {
				w.alone.Store(true)
			}
		}
	}
}

// do sends the request that build makes. A DoH3 request that dnsdist lost for the
// reason of finWatch did not reach the backend and is sent again.
func (e *deviceEdge) do(t *testing.T, protocol string, build func() *http.Request) (*http.Response, []byte, error) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		c, watch := e.h2, new(finWatch)
		var h3 *http3.Transport
		if protocol == "DoH3" {
			h3 = &http3.Transport{TLSClientConfig: e.tls.Clone(), QUICConfig: &quic.Config{Tracer: watch.tracer}}
			c = &http.Client{Transport: h3, Timeout: 2 * time.Second}
		}
		resp, err := c.Do(build())
		var data []byte
		if err == nil {
			data, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
		if h3 != nil {
			_ = h3.Close()
		}
		if err == nil || !watch.alone.Load() || attempt == 6 {
			return resp, data, err
		}
	}
}

func (b *deviceBackend) startEdge(t *testing.T, parent string, renderer Renderer, mode edge.DeviceMode, ids edge.ClientIDs) *deviceEdge {
	t.Helper()
	dir, err := os.MkdirTemp(parent, "edge-devices-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })  //nolint:gosec // the directory MkdirTemp just made
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // the daemon reads the config as another user
		t.Fatal(err)
	}
	cert, key := certificateForTest(t, 1)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(cert)
	e := &deviceEdge{tls: &tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12}}

	ports := map[edge.Protocol]int{}
	for _, p := range edge.AllProtocols {
		_, port, _ := net.SplitHostPort(freePort(t))
		ports[p], _ = strconv.Atoi(port)
	}
	credentials, err := edge.NewCredentials()
	if err != nil {
		t.Fatal(err)
	}
	top, err := edge.Build(edge.Options{
		ServerID: "edge-devices", Listen: []string{"127.0.0.1"}, Protocols: edge.AllProtocols, Ports: ports,
		CertFile: "/cfg/tls.crt", KeyFile: "/cfg/tls.key", PoolResolver: "firstAvailable", API: freePort(t), Console: freePort(t),
		ProxyProtocolSecret: b.secret, ClientIDs: ids, Devices: mode, Dnstap: &edge.Dnstap{Target: "tcp:" + b.dnstap},
	}, []edge.Backend{{Name: "node-a", Address: b.addr}}, credentials)
	if err != nil {
		t.Fatal(err)
	}
	for i := range top.Pools {
		if top.Pools[i].Name == edge.PoolResolver {
			// The supervisor attaches it once it is qualified. It is here to show that
			// no device gets an answer of it.
			top.Pools[i].Cache = edge.DefaultResolverCache()
		}
	}
	files, err := renderer.Render(top)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, File{Name: "tls.crt", Data: cert}, File{Name: "tls.key", Data: key}) {
		if err := os.WriteFile(filepath.Join(dir, f.Name), f.Data, 0o644); err != nil { //nolint:gosec // read by the daemon's user; fixture credentials
			t.Fatal(err)
		}
	}

	name := "edge-devices-live-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	docker := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "docker", append([]string{"--host", "unix:///tmp/kudurru-lab-docker.sock"}, args...)...).CombinedOutput() //nolint:gosec // fixed test daemon, owned fixture
	}
	e.log = func() string {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		logs, _ := docker(ctx, "logs", name)
		return string(logs)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs := e.log()
			t.Logf("dnsdist log tail:\n%s", logs[max(0, len(logs)-1000):])
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = docker(ctx, "rm", "--force", name)
	})
	if out, err := docker(t.Context(), "run", "-d", "--name", name, "--network", "host", "-v", dir+":/cfg:ro", "--entrypoint", "dnsdist", consoleLabImage,
		"--supervised", "--disable-syslog", "-C", "/cfg/"+renderer.Main()); err != nil {
		t.Fatalf("start dnsdist: %v %s", err, out)
	}

	address := func(p edge.Protocol) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(ports[p])) }
	e.do53, e.dot, e.doh, e.doh3 = address(edge.Do53), address(edge.DoT), address(edge.DoH), address(edge.DoH3)
	h2 := &http.Transport{TLSClientConfig: e.tls.Clone(), ForceAttemptHTTP2: true}
	t.Cleanup(h2.CloseIdleConnections)
	e.h2 = &http.Client{Transport: h2, Timeout: 5 * time.Second}
	labWait(t, "the edge answers", func() bool {
		m, _, err := (&dns.Client{Timeout: time.Second}).Exchange(question("ready.example.", dns.TypeA), e.do53)
		return err == nil && m.Rcode == dns.RcodeSuccess
	})
	return e
}

func question(name string, qtype uint16) *dns.Msg {
	q := new(dns.Msg)
	q.SetQuestion(name, qtype)
	q.SetEdns0(1232, false)
	return q
}

// ask sends q and returns the HTTP status, and for a 200 the answer: the text of its
// first record, or else its refusal of dev-docs/device-agent.md 5.8.
func (e *deviceEdge) ask(t *testing.T, protocol, method, path string, q *dns.Msg, authorization ...string) (status int, answer string) {
	t.Helper()
	q.Id = 0
	wire, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	target := "https://" + e.doh + path
	if protocol == "DoH3" {
		target = "https://" + e.doh3 + path
	}
	if method == http.MethodGet {
		target += "?dns=" + base64.RawURLEncoding.EncodeToString(wire)
	}
	resp, data, err := e.do(t, protocol, func() *http.Request {
		var body io.Reader
		if method == http.MethodPost {
			body = bytes.NewReader(wire)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, target, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/dns-message")
		req.Header["Authorization"] = authorization
		return req
	})
	if err != nil {
		t.Fatalf("%s %s %s: %v", protocol, method, q.Question[0].Name, err)
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, ""
	}
	m := new(dns.Msg)
	if err := m.Unpack(data); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, answerText(m)
}

func answerText(m *dns.Msg) string {
	if len(m.Answer) > 0 {
		switch rr := m.Answer[0].(type) {
		case *dns.A:
			return rr.A.String()
		case *dns.TXT:
			return strings.Join(rr.Txt, "")
		}
	}
	if opt := m.IsEdns0(); opt != nil {
		for _, o := range opt.Option {
			if ede, ok := o.(*dns.EDNS0_EDE); ok {
				if r, ok := deviceproto.ParseRefusal(m.Rcode, ede.InfoCode, ede.ExtraText); ok {
					return string(r)
				}
			}
		}
	}
	return dns.RcodeToString[m.Rcode]
}

// TestDevicesLiveDnsdist runs the pinned dnsdist with the configuration of both
// renderers in front of the real query path (dev-docs/device-agent.md 5.6, 5.13, 18),
// over DoH and over DoH3. A credential in the header and one in the path make the
// backend see the device and nobody else; what does not verify is refused there, what
// is malformed in the edge, and neither ever becomes an anonymous client: not in an
// answer, not in the edge's cache and not in the query log that its dnstap output feeds.
func TestDevicesLiveDnsdist(t *testing.T) {
	if os.Getenv("KUDURRU_EDGE_LIVE") != "1" {
		t.Skip("set KUDURRU_EDGE_LIVE=1 and KUDURRU_EDGE_LIVE_WORKDIR for the pinned dnsdist device acceptance")
	}
	parent := os.Getenv("KUDURRU_EDGE_LIVE_WORKDIR")
	if !filepath.IsAbs(parent) {
		t.Fatal("an absolute scratch parent the Docker daemon can read is required")
	}
	laptop, header := devicetest.New(t, "laptop", "default/roaming", devicecred.FormHeader)
	phone, path := devicetest.New(t, "phone", "default/roaming", devicecred.FormPath)
	unknown, _ := devicecred.Generate(devicecred.FormHeader)
	unknownPath, _ := devicecred.Generate(devicecred.FormPath)
	token, _ := devicecred.NewToken()
	bearer := func(v string) []string { return []string{"Bearer " + v} }

	const doh = "/dns-query"
	type request struct {
		name          string // of the case, and with ".example." the question
		path          string // default doh
		authorization []string
		status        int    // default 200
		answer        string // of a 200
		device        string // the device the backend sees
		clientID      string // the client ID the backend sees
	}
	refused := string(deviceproto.RefusalUnknown)
	common := []request{
		{name: "header", authorization: bearer(header), answer: answerDevice, device: "laptop"},
		{name: "header-scheme-and-blanks", authorization: []string{"bEARER \t " + header}, answer: answerDevice, device: "laptop"},
		{name: "path", path: doh + "/" + path, answer: answerDevice, device: "phone"},
		{name: "path-upper-case", path: doh + "/" + strings.ToUpper(path), answer: answerDevice, device: "phone"},
		{name: "both", path: doh + "/" + path, authorization: bearer(header), answer: answerDevice, device: "laptop"},
		{name: "both-path-broken", path: doh + "/" + path[:40] + "_", authorization: bearer(header), answer: answerDevice, device: "laptop"},
		{name: "path-and-proxy-login", path: doh + "/" + path, authorization: []string{"Basic Zm9vOmJhcg=="}, answer: answerDevice, device: "phone"},
		{name: "unknown", authorization: bearer(unknown), answer: refused},
		{name: "unknown-path", path: doh + "/" + unknownPath, answer: refused},
		{name: "wrong-secret", authorization: bearer(header[:17] + unknown[17:]), answer: refused},
		{name: "broken-header", authorization: bearer(header[:59]), status: http.StatusForbidden},
		{name: "broken-header-longer", authorization: bearer(header + "A"), status: http.StatusForbidden},
		{name: "broken-header-alphabet", authorization: bearer(header[:59] + "="), status: http.StatusForbidden},
		{name: "enrollment-token", authorization: bearer(token), status: http.StatusForbidden},
		{name: "path-form-in-header", authorization: bearer("kdd_" + path[4:]), status: http.StatusForbidden},
		{name: "broken-header-good-path", path: doh + "/" + path, authorization: bearer(header[:59]), status: http.StatusForbidden},
		{name: "broken-path", path: doh + "/" + path[:48], status: http.StatusForbidden},
		{name: "broken-path-longer", path: doh + "/" + path + "a", status: http.StatusForbidden},
		{name: "escaped-path", path: doh + "/%6bdd-" + path[4:], status: http.StatusNotFound},
		{name: "deeper-path", path: doh + "/" + path + "/x", status: http.StatusForbidden},
		{name: "slash", path: doh + "/", status: http.StatusNotFound},
		{name: "longer-path", path: doh + "x", status: http.StatusNotFound},
		{name: "other-path", path: "/" + path, status: http.StatusNotFound},
	}
	nobody := []request{
		{name: "nothing", answer: answerAnonymous},
		{name: "proxy-login", authorization: []string{"Basic Zm9vOmJhcg=="}, answer: answerAnonymous},
		{name: "other-token", authorization: bearer("ghp_0123456789"), answer: answerAnonymous},
	}
	for name, tc := range map[string]struct {
		mode     edge.DeviceMode
		ids      edge.ClientIDs
		requests []request
	}{
		"allow": {edge.DevicesAllow, edge.ClientIDs{}, append([]request{{name: "client-id", path: doh + "/phone-1", status: http.StatusNotFound}}, nobody...)},
		"allow with client IDs": {edge.DevicesAllow, edge.ClientIDs{Domain: "dot.example.com", Paths: true}, append([]request{
			{name: "client-id", path: doh + "/Phone-1", answer: answerAnonymous, clientID: "phone-1"},
			{name: "client-id-and-header", path: doh + "/phone-1", authorization: bearer(header), answer: answerDevice, device: "laptop"},
			{name: "client-id-broken", path: doh + "/phone_1", status: http.StatusNotFound},
			{name: "client-id-broken-and-header", path: doh + "/phone_1", authorization: bearer(header), status: http.StatusNotFound},
		}, nobody...)},
		"only": {edge.DevicesOnly, edge.ClientIDs{Paths: true}, []request{
			{name: "nothing", status: http.StatusForbidden},
			{name: "proxy-login", authorization: []string{"Basic Zm9vOmJhcg=="}, status: http.StatusForbidden},
			{name: "client-id", path: doh + "/phone-1", status: http.StatusForbidden},
		}},
	} {
		for _, renderer := range []Renderer{YAMLRenderer{}, LuaRenderer{}} {
			t.Run(name+"/"+renderer.Name(), func(t *testing.T) {
				backend := startDeviceBackend(t, laptop, phone)
				e := backend.startEdge(t, parent, renderer, tc.mode, tc.ids)
				for _, protocol := range []string{"DoH", "DoH3"} {
					before := func(name string) string { return name + "." + strings.ToLower(protocol) + ".example." }
					for i, r := range append(append([]request(nil), common...), tc.requests...) {
						qname := before(r.name)
						if r.path == "" {
							r.path = doh
						}
						if r.status == 0 {
							r.status = http.StatusOK
						}
						method := []string{http.MethodPost, http.MethodGet}[i%2]
						status, answer := e.ask(t, protocol, method, r.path, question(qname, dns.TypeA), r.authorization...)
						if status != r.status || answer != r.answer {
							t.Errorf("%s %s %s: HTTP %d %q, want %d %q", protocol, method, r.name, status, answer, r.status, r.answer)
						}
						clients := backend.clients(qname)
						if r.status != http.StatusOK {
							if len(clients) != 0 {
								t.Errorf("%s %s: the backend got the query", protocol, r.name)
							}
							continue
						}
						if len(clients) != 1 {
							t.Errorf("%s %s: %d queries at the backend", protocol, r.name, len(clients))
							continue
						}
						c := clients[0]
						device := ""
						if c.Device.Verified() {
							device = c.Device.Identity.Name
						}
						if device != r.device || c.ClientID != r.clientID || (c.Device != nil) != (r.answer != answerAnonymous) || c.Addr.Addr().String() != "127.0.0.1" {
							t.Errorf("%s %s: the backend saw device %q (credential %v), client ID %q, address %s", protocol, r.name, device, c.Device != nil, c.ClientID, c.Addr)
						}
					}

					// dnsdist shows its rules one of several Authorization headers, the last over
					// DoH and the first over DoH3. With two for kudurru that does not matter.
					for i, two := range [][]string{{"Bearer " + header, "Bearer " + header[:59]}, {"Bearer " + header[:59], "Bearer " + header}} {
						status, answer := e.ask(t, protocol, http.MethodPost, doh, question(before("two-headers-"+strconv.Itoa(i)), dns.TypeA), two...)
						if status != http.StatusForbidden && answer != answerDevice {
							t.Errorf("%s with two credentials: HTTP %d %q", protocol, status, answer)
						}
					}

					// dnsdist repeats a query over TCP when the answer did not fit into a datagram,
					// and the credential goes with it.
					for name, authorization := range map[string][]string{answerDevice: bearer(header), answerAnonymous: nil, refused: bearer(unknown)} {
						if authorization == nil && tc.mode == edge.DevicesOnly {
							continue
						}
						qname := before(bigAnswer + strings.ReplaceAll(name, ".", "-"))
						status, got := e.ask(t, protocol, http.MethodPost, doh, question(qname, dns.TypeTXT), authorization...)
						if name != refused {
							got = strings.TrimRight(got, "x")
						}
						if status != http.StatusOK || got != name {
							t.Errorf("%s: a long answer: HTTP %d %q, want %q", protocol, status, got, name)
						}
						for _, c := range backend.clients(qname) {
							if (c.Device != nil) != (authorization != nil) || c.Device.Verified() != (name == answerDevice) {
								t.Errorf("%s: a query for a long answer came as %+v", protocol, c)
							}
						}
					}

					// Built-in names (5.7, 6.3). The word device is only for a verified one.
					health, version := question(deviceproto.HealthName, dns.TypeTXT), question("version.bind.", dns.TypeTXT)
					version.Question[0].Qclass = dns.ClassCHAOS
					if _, got := e.ask(t, protocol, http.MethodPost, doh, health, bearer(header)...); got != "node-a 0 device" {
						t.Errorf("%s: health text of a device: %q", protocol, got)
					}
					for _, q := range []*dns.Msg{health, version} {
						if _, got := e.ask(t, protocol, http.MethodPost, doh, q, bearer(unknown)...); got != refused {
							t.Errorf("%s: %s for an unknown credential: %q", protocol, q.Question[0].Name, got)
						}
					}

					// The edge's cache holds the answer of anonymous clients. A device neither
					// gets it nor puts its own in.
					cached := before("cached")
					plain := func() string {
						m, _, err := (&dns.Client{Timeout: 3 * time.Second}).Exchange(question(cached, dns.TypeA), e.do53)
						if err != nil {
							t.Fatal(err)
						}
						return answerText(m)
					}
					device := func() string {
						_, got := e.ask(t, protocol, http.MethodPost, doh, question(cached, dns.TypeA), bearer(header)...)
						return got
					}
					for i, step := range []struct {
						ask     func() string
						want    string
						queries int // at the backend by now
					}{{device, answerDevice, 1}, {plain, answerAnonymous, 2}, {plain, answerAnonymous, 2}, {device, answerDevice, 3}, {plain, answerAnonymous, 3}} {
						if got := step.ask(); got != step.want || len(backend.clients(cached)) != step.queries {
							t.Errorf("%s cache step %d: %q with %d queries at the backend, want %q with %d", protocol, i, got, len(backend.clients(cached)), step.want, step.queries)
						}
					}
				}

				// The other frontends serve everybody, and a credential in a server name is
				// neither a device nor a client ID (5.14).
				for _, server := range []string{"localhost", path + ".dot.example.com"} {
					qname := "dot-" + strconv.Itoa(len(server)) + ".example."
					m, _, err := (&dns.Client{Net: "tcp-tls", Timeout: 3 * time.Second, TLSConfig: &tls.Config{ServerName: server, InsecureSkipVerify: true}}).Exchange(question(qname, dns.TypeA), e.dot) //nolint:gosec // the certificate does not name the device
					if err != nil {
						t.Fatal(err)
					}
					if clients := backend.clients(qname); answerText(m) != answerAnonymous || len(clients) != 1 || clients[0].Device != nil || clients[0].ClientID != "" {
						t.Errorf("DoT with server name %d characters long: %q, %d queries", len(server), answerText(m), len(clients))
					}
				}

				e.checkRawRequests(t, backend, header, unknown)
				backend.checkRows(t, e)
				logs := e.log()
				for _, secret := range []string{header, path, unknown, unknownPath, token, header[17:], path[17:]} {
					if strings.Contains(logs, secret) || strings.Contains(logs, url.QueryEscape(secret)) {
						t.Error("dnsdist logged a credential")
					}
				}
			})
		}
	}
	t.Log("PASS pinned dnsdist: header and path credentials reach the backend over DoH and DoH3, malformed ones are answered with HTTP 403 by the edge")
}

// checkRows compares the query log with what the backend saw. The edge's dnstap output
// adds rows for its own answers; none may come from a query with a credential.
func (b *deviceBackend) checkRows(t *testing.T, e *deviceEdge) {
	t.Helper()
	// dnsdist sends its messages in order, so the last cache hit is the end.
	const last = "last.example."
	hits := func() (n int) {
		for _, row := range b.rows.snapshot() {
			if row.Name == last && row.Origin == "edge-devices" {
				n++
			}
		}
		return n
	}
	for range 2 {
		if _, _, err := (&dns.Client{Timeout: 3 * time.Second}).Exchange(question(last, dns.TypeA), e.do53); err != nil {
			t.Fatal(err)
		}
	}
	labWait(t, "the edge's dnstap message of the last query", func() bool { return hits() == 1 })
	devices := 0
	for _, row := range b.rows.snapshot() {
		first, _, _ := strings.Cut(row.Name, ".")
		fromEdge := row.Origin == "edge-devices"
		switch {
		case row.ClientName == "device:laptop" || row.ClientName == "device:phone":
			devices++
			if fromEdge || row.Client.IsValid() && !row.Client.IsUnspecified() {
				t.Errorf("row of a device: origin %q, address %s", row.Origin, row.Client)
			}
		case fromEdge && first != "cached" && first != "last":
			t.Errorf("the edge logged %s as an anonymous query", row.Name)
		case !fromEdge && (strings.HasPrefix(first, "unknown") || first == "wrong-secret"):
			t.Errorf("a credential that does not verify is in the query log: %s", row.Name)
		}
	}
	if devices == 0 {
		t.Error("no query of a device was logged")
	}
}
