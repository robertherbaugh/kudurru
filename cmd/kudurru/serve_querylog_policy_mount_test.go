package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/inventory"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/querylog/sinks/dnstap"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/validator"
)

// The loopback clients of the queryLog policy mounts.
const (
	policyLogged   = "127.0.0.1" // no policy sets queryLog
	policyExcluded = "127.0.0.2" // queryLog: false
	policyOverride = "127.0.0.3" // queryLog: true above a lower false
	policyOffHours = "127.0.0.4" // queryLog: false, outside its schedule
	policyInHours  = "127.0.0.5" // queryLog: false, inside its schedule
)

func queryLogPolicy(name string, priority int, queryLog *bool, schedule *public.Schedule, groups ...string) *public.Policy {
	return &public.Policy{TypeMeta: metav1.TypeMeta{APIVersion: public.GroupVersion.String(), Kind: "Policy"}, ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: public.PolicySpec{ClientGroupRefs: groups, BlockListRefs: []string{"blocked"}, Priority: priority, QueryLog: queryLog, Schedule: schedule}}
}

// queryLogPolicyObjects are the block list, client groups and policies of
// the mounts. The scheduled policies run all day: one on today and its
// neighbors, one only on the weekday three days from now.
func queryLogPolicyObjects() []store.Object {
	off, on := false, true
	day := func(offset int) string {
		return strings.ToLower(time.Now().UTC().AddDate(0, 0, offset).Weekday().String()[:3])
	}
	group := func(name string, clients ...string) *public.ClientGroup {
		g := &public.ClientGroup{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}}
		for _, ip := range clients {
			g.Spec.Clients = append(g.Spec.Clients, public.ClientMatcher{IP: ip})
		}
		return g
	}
	return []store.Object{
		&public.BlockList{ObjectMeta: metav1.ObjectMeta{Name: "blocked", Namespace: "default"}, Spec: public.BlockListSpec{Sources: []public.ListSource{{Inline: []string{"blocked.example"}, Format: "domains"}}}},
		group("private", policyExcluded, policyOverride),
		group("audited", policyOverride),
		group("off-hours", policyOffHours),
		group("in-hours", policyInHours),
		queryLogPolicy("default", 0, nil, nil),
		queryLogPolicy("private", 10, &off, nil, "private"),
		queryLogPolicy("audited", 20, &on, nil, "audited"),
		queryLogPolicy("off-hours", 10, &off, &public.Schedule{Weekdays: []string{day(3)}, Start: "00:00", End: "00:00", TZ: "UTC"}, "off-hours"),
		queryLogPolicy("in-hours", 10, &off, &public.Schedule{Weekdays: []string{day(-1), day(0), day(1)}, Start: "00:00", End: "00:00", TZ: "UTC"}, "in-hours"),
	}
}

// queryFrom sends one UDP query from the loopback address client.
func queryFrom(t *testing.T, server, client string, port int, name string, qtype uint16) *dns.Msg {
	t.Helper()
	q := new(dns.Msg)
	q.SetQuestion(name, qtype)
	c := &dns.Client{Net: "udp", Timeout: 5 * time.Second, Dialer: &net.Dialer{LocalAddr: &net.UDPAddr{IP: net.ParseIP(client), Port: port}}}
	a, _, err := c.Exchange(q, server)
	if err != nil || a == nil {
		t.Fatalf("query %s from %s was not answered: %v", name, client, err)
	}
	return a
}

// sendAnswers reports one CLIENT_RESPONSE per client to a dnstap listener,
// as identity.
func sendAnswers(t *testing.T, listener, identity, name string, port uint16, at time.Time, clients ...string) {
	t.Helper()
	conn, err := net.Dial("tcp", listener)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := dnstap.NewReader(conn)
	write := func(b []byte) {
		t.Helper()
		if _, err := conn.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	write(dnstap.AppendControl(nil, dnstap.ControlReady, dnstap.ContentType))
	if _, err := reader.ReadControl(dnstap.ControlAccept); err != nil {
		t.Fatal(err)
	}
	write(dnstap.AppendControl(nil, dnstap.ControlStart, dnstap.ContentType))
	for _, client := range clients {
		q := new(dns.Msg)
		q.SetQuestion(name, dns.TypeA)
		wire, err := new(dns.Msg).SetReply(q).Pack()
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := dnstap.AppendFrame(nil, nil, &dnstap.Frame{Identity: []byte(identity), Message: dnstap.Message{Type: dnstap.ClientResponse, SocketFamily: dnstap.FamilyINET, SocketProtocol: dnstap.ProtocolUDP,
			QueryAddress: netip.MustParseAddr(client).AsSlice(), QueryPort: port, QueryTime: at, ResponseTime: at.Add(time.Millisecond), ResponseMessage: wire}})
		write(dnstap.AppendData(nil, payload))
	}
	write(dnstap.AppendControl(nil, dnstap.ControlStop))
	if _, err := reader.ReadControl(dnstap.ControlFinish); err != nil {
		t.Fatal(err)
	}
}

// loopbackPort reserves a free UDP port on client.
func loopbackPort(t *testing.T, client string) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", client+":0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pc.Close() }()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

// TestRunServeQuerylogPolicyExclusion is the mounted proof of a policy's
// queryLog on the complete SQLite runtime: a local zone, a cache hit, a
// blocked and a forwarded name, an ANY query the ingress stage refuses before
// identification, and the messages of a dnstap front end. The excluded client
// is in neither the query log nor the statistics. Priority and schedule
// select the policy as they do for blocking, and a change of queryLog applies
// without a restart.
func TestRunServeQuerylogPolicyExclusion(t *testing.T) {
	cfg, _ := mountedTestConfig(t)
	cfg.Auth.IdentityProviders = nil
	cfg.Cache.MaxEntries = 1000
	cfg.DNSSEC.Enabled = false
	cfg.RateLimit.Enabled = false
	cfg.Querylog.Enabled = true
	cfg.Querylog.Exclude.SUDN = false
	cfg.Listeners.Metrics.Address = offlineFreeAddress(t, "tcp")
	listen := offlineFreeAddress(t, "tcp")
	cfg.Listeners.Dnstap = []config.DnstapListener{{Address: "tcp:" + listen, AllowFrom: []string{"127.0.0.1"}, UnforwardedIdentities: []string{"edge-1"}}}
	cfg.Upstreams.Groups = map[string]config.UpstreamGroup{"default": {Servers: []string{sinkUpstream(t, net.IPv4(192, 0, 2, 95))}, Strategy: "strict", Timeout: config.Duration(4 * time.Second)}}
	v, err := validator.New()
	if err != nil {
		t.Fatal(err)
	}
	st, local, _, err := openStore(t.Context(), cfg, v, prometheus.NewRegistry(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	objects := append(queryLogPolicyObjects(),
		&public.DNSZone{ObjectMeta: metav1.ObjectMeta{Name: "corp"}, Spec: public.DNSZoneSpec{ZoneName: "corp.example.", Type: public.ZoneTypePrimary, Policy: public.ZonePolicy{QueryAccess: public.AccessAllow}}},
		&public.DNSRecordSet{ObjectMeta: metav1.ObjectMeta{Name: "corp", Namespace: "default"}, Spec: public.DNSRecordSetSpec{ZoneRef: public.ObjectRef{Name: "corp"}, Endpoints: []public.Endpoint{{DNSName: "host.corp.example.", RecordType: "A", Targets: []string{"192.0.2.81"}, RecordTTL: 300}}}})
	for _, obj := range objects {
		if _, err := st.Apply(t.Context(), obj, store.ApplyOptions{Manager: store.ManagerAPI}); err != nil {
			t.Fatal(err)
		}
	}
	if err := local.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runServe(ctx, cfg, "") }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error("queryLog policy mount shutdown", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("queryLog policy mount failed to join")
		}
	}()
	wait := func(what string, fn func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !fn() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait("the mount to become ready", func() bool {
		return offlineHTTPStatus(cfg.Listeners.Ops.Address, "/healthz/ready") == http.StatusOK
	})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	base := "http://" + cfg.Listeners.API.Address + api.BasePath
	var login api.SessionInfo
	mountedFactorRequest(t, client, base, http.MethodPost, "/auth/login", "", api.LoginRequest{Username: "admin", Password: "mounted-test-password-1"}, http.StatusOK, &login)
	server := cfg.Listeners.DNS[0].Address
	// logged lists "client domain status", sorted.
	logged := func() []string {
		t.Helper()
		var out api.QueriesBody
		mountedFactorRequest(t, client, base, http.MethodGet, "/queries?limit=100", "", nil, http.StatusOK, &out)
		var rows []string
		for _, row := range out.Queries {
			rows = append(rows, row.Client.IP+" "+row.Domain+" "+row.Status)
		}
		slices.Sort(rows)
		return rows
	}
	var want []string
	// expect waits until the log holds exactly the rows added to want. The
	// collector is FIFO, so the row of a later query proves that an earlier
	// one was not stored.
	expect := func(what string, rows ...string) {
		t.Helper()
		want = append(want, rows...)
		slices.Sort(want)
		wait(what, func() bool { return len(logged()) >= len(want) })
		if got := logged(); !slices.Equal(got, want) {
			t.Fatalf("%s: logged\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}

	// Every kind of answer, the excluded client first.
	for _, from := range []string{policyExcluded, policyInHours, policyLogged} {
		label := "c" + from[len(from)-1:]
		for _, q := range []struct {
			name  string
			qtype uint16
			rcode int
		}{
			{"host.corp.example.", dns.TypeA, dns.RcodeSuccess},
			{label + ".forwarded.example.", dns.TypeA, dns.RcodeSuccess},
			{label + ".forwarded.example.", dns.TypeA, dns.RcodeSuccess}, // from the cache
			{"blocked.example.", dns.TypeA, -1},
			{"any.example.", dns.TypeANY, dns.RcodeRefused},
		} {
			if a := queryFrom(t, server, from, 0, q.name, q.qtype); q.rcode >= 0 && a.Rcode != q.rcode {
				t.Fatalf("%s from %s: rcode %s", q.name, from, dns.RcodeToString[a.Rcode])
			}
		}
	}
	expect("one row per answer of the logged client",
		policyLogged+" host.corp.example authoritative",
		policyLogged+" c1.forwarded.example forwarded",
		policyLogged+" c1.forwarded.example cached",
		policyLogged+" blocked.example blocked_exact",
		policyLogged+" any.example refused_acl")

	// Priority and schedule choose the policy whose queryLog counts.
	queryFrom(t, server, policyOverride, 0, "host.corp.example.", dns.TypeA)
	queryFrom(t, server, policyOverride, 0, "any.example.", dns.TypeANY)
	queryFrom(t, server, policyOffHours, 0, "host.corp.example.", dns.TypeA)
	expect("a higher-priority true and a policy outside its schedule",
		policyOverride+" host.corp.example authoritative",
		policyOverride+" any.example refused_acl",
		policyOffHours+" host.corp.example authoritative")

	// A front end reports a query it forwarded here, and answers of its own.
	frames := func(result string) float64 {
		v, _ := mountedMetric(t, cfg.Listeners.Metrics.Address, "kudurru_querylog_dnstap_frames_total", `result="`+result+`"`)
		return v
	}
	port := loopbackPort(t, policyExcluded)
	sent := time.Now()
	queryFrom(t, server, policyExcluded, port, "relayed.example.", dns.TypeA)
	sendAnswers(t, listen, "relay", "relayed.example.", uint16(port), sent, policyExcluded) //nolint:gosec // G115: a port
	wait("the relayed query to be recognized", func() bool { return frames(dnstap.ResultDuplicate) == 1 })
	sendAnswers(t, listen, "edge-1", "edge.example.", 41000, time.Now(), policyExcluded, policyInHours, policyOverride, policyLogged)
	expect("the front end's own answers",
		policyOverride+" edge.example unknown",
		policyLogged+" edge.example unknown")

	// The statistics count the logged queries only.
	var summary api.SummaryBody
	wait("the statistics", func() bool {
		mountedFactorRequest(t, client, base, http.MethodGet, "/stats/summary", "", nil, http.StatusOK, &summary)
		return summary.Queries.Total >= int64(len(want))
	})
	if summary.Queries.Total != int64(len(want)) || summary.Clients.Active != 3 {
		t.Fatalf("statistics count %d queries of %d clients, want %d of 3", summary.Queries.Total, summary.Clients.Active, len(want))
	}

	// A change of queryLog applies to the next query, both ways.
	change := func(value *bool) {
		t.Helper()
		path := "/objects/policies/default/private"
		mountedFactorRequest(t, client, base, http.MethodPut, path, login.CSRF, queryLogPolicy("private", 10, value, nil, "private"), http.StatusOK, nil)
		wait("the policy change", func() bool {
			var got public.Policy
			mountedFactorRequest(t, client, base, http.MethodGet, path, "", nil, http.StatusOK, &got)
			return (got.Spec.QueryLog == nil) == (value == nil)
		})
	}
	change(nil)
	queryFrom(t, server, policyExcluded, 0, "host.corp.example.", dns.TypeA)
	queryFrom(t, server, policyExcluded, 0, "any.example.", dns.TypeANY)
	expect("queryLog removed",
		policyExcluded+" host.corp.example authoritative",
		policyExcluded+" any.example refused_acl")
	off := false
	change(&off)
	queryFrom(t, server, policyExcluded, 0, "host.corp.example.", dns.TypeA)
	queryFrom(t, server, policyExcluded, 0, "any.example.", dns.TypeANY)
	queryFrom(t, server, policyLogged, 0, "host.corp.example.", dns.TypeA)
	expect("queryLog false again", policyLogged+" host.corp.example authoritative")
}

// TestExcludedByPolicyWithoutAServingRuntime: the dnstap listeners are bound
// before the serving runtime. Until a policy index or a publication exists
// they exclude nothing, as DNS queries do; then they decide for the client at
// the time of the event, through a lease they give back.
func TestExcludedByPolicyWithoutAServingRuntime(t *testing.T) {
	off := false
	ix := policy.Build(policy.Input{
		ClientGroups: []*public.ClientGroup{{ObjectMeta: metav1.ObjectMeta{Name: "private", Namespace: "default"}, Spec: public.ClientGroupSpec{Clients: []public.ClientMatcher{{IP: policyExcluded}}}}},
		Policies:     []*public.Policy{queryLogPolicy("private", 10, &off, &public.Schedule{Weekdays: []string{"mon"}, Start: "08:00", End: "12:00", TZ: "UTC"}, "private")},
	}, policy.Options{})
	excluded, other := netip.MustParseAddr(policyExcluded), netip.MustParseAddr(policyLogged)
	monday := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

	runtime := &querylogRuntime{}
	if runtime.excluded(excluded, monday) {
		t.Fatal("excluded a client before a policy source was bound")
	}
	// Kubernetes: the index appears once the configuration is synced.
	var live *policy.Index
	stage := identify.New(nil, nil)
	stage.Capture = func(*pipeline.Request) (*policy.Index, error) {
		if live == nil {
			return nil, pipeline.ErrServingCapture
		}
		return live, nil
	}
	runtime.bindPolicy(excludedByPolicy(stage, nil))
	if runtime.excluded(excluded, monday) {
		t.Fatal("excluded a client without a policy index")
	}
	live = ix
	if !runtime.excluded(excluded, monday) || runtime.excluded(excluded, monday.Add(4*time.Hour)) || runtime.excluded(other, monday) || runtime.excluded(netip.Addr{}, monday) {
		t.Fatal("the decision does not follow the client and the event time")
	}
	// SQLite: the decision comes from the publication's own lease.
	stage.CaptureInventory = func(*pipeline.Request) (*inventory.Snapshot, error) { return nil, nil }
	lease := &countedLease{}
	var failure error
	runtime.bindPolicy(excludedByPolicy(stage, func(*pipeline.Request) (pipeline.ServingLease, error) {
		if failure != nil {
			return nil, failure
		}
		lease.held++
		return lease, nil
	}))
	if !runtime.excluded(excluded, monday) || lease.held != 0 {
		t.Fatalf("captured decision wrong, or %d leases still held", lease.held)
	}
	failure = pipeline.ErrServingCapture
	if runtime.excluded(excluded, monday) {
		t.Fatal("excluded a client without a publication")
	}
}

type countedLease struct{ held int }

func (*countedLease) Value() any                              { return struct{}{} }
func (l *countedLease) Clone() (pipeline.ServingLease, error) { l.held++; return l, nil }
func (l *countedLease) Release()                              { l.held-- }
