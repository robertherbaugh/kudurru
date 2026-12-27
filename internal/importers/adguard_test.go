package importers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/querylog"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
	logstage "github.com/robertherbaugh/kudurru/internal/stages/log"
)

func TestAdGuardOfflineFixture(t *testing.T) {
	b, err := os.ReadFile("testdata/adguard.yaml")
	if err != nil {
		t.Fatal(err)
	}
	req := OfflineRequest{Namespace: "dns", LocalZones: []string{"home.arpa"}, NameserverAddresses: []string{"192.0.2.99"}}
	p, err := PreviewAdGuard(t.Context(), req, strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	for _, secret := range []string{"secret-auth-marker", "secret-key-marker", "secret-url-marker", "secret-rule-marker", "/secret-key-marker"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("source secret leaked")
		}
	}
	if p.Source.Type != "adguard" || p.Source.URL != "" || len(p.Objects) != 7 || len(p.Zones) != 1 {
		t.Fatalf("unexpected plan shape: %s", raw)
	}
	upstreams := p.Settings["upstreams"].(map[string]any)
	groups := upstreams["groups"].(map[string]any)
	if len(groups) != 2 || groups["default"].(map[string]any)["strategy"] != "strict" {
		t.Fatal("lost upstream groups")
	}
	policies := 0
	records := 0
	for _, doc := range p.Objects {
		spec := doc["spec"].(map[string]any)
		switch doc["kind"] {
		case "Policy":
			policies++
			if doc["metadata"].(map[string]any)["name"] == "default" {
				if spec["blockMode"] != "nxdomain" || len(spec["blockListRefs"].([]any)) != 1 {
					t.Fatal("wrong default filtering")
				}
			} else {
				if _, ok := spec["blockListRefs"]; ok {
					t.Fatal("disabled client inherited filtering")
				}
				if spec["queryLog"] != false {
					t.Fatal("client log privacy lost")
				}
			}
		case "DNSRecordSet":
			records++
			if len(spec["endpoints"].([]any)) != 3 {
				t.Fatal("local IP/CNAME or generated NS record lost")
			}
		}
	}
	if policies != 2 || records != 1 {
		t.Fatal("missing policy or records")
	}
	again, err := PreviewAdGuard(t.Context(), req, strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	other, _ := json.Marshal(again)
	if string(raw) != string(other) {
		t.Fatal("preview is not deterministic")
	}
	warnings := strings.Join(p.Warnings, " ")
	for _, part := range []string{"unsupported settings", "user_rules", "wildcard", "authoritative", "not inspected offline"} {
		if !strings.Contains(warnings, part) {
			t.Fatalf("missing loss %s", part)
		}
	}
}

// TestAdGuardIgnoredClientStaysOutOfTheQueryLog: the policy imported for the
// fixture's client with ignore_querylog: true (192.0.2.20) keeps its queries
// out of the log, and another client is still logged.
func TestAdGuardIgnoredClientStaysOutOfTheQueryLog(t *testing.T) {
	b, err := os.ReadFile("testdata/adguard.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := PreviewAdGuard(t.Context(), OfflineRequest{Namespace: "dns", LocalZones: []string{"home.arpa"}, NameserverAddresses: []string{"192.0.2.99"}}, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var in policy.Input
	for _, doc := range p.Objects {
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		switch doc["kind"] {
		case "ClientGroup":
			group := &public.ClientGroup{}
			if err := json.Unmarshal(raw, group); err != nil {
				t.Fatal(err)
			}
			in.ClientGroups = append(in.ClientGroups, group)
		case "Policy":
			pol := &public.Policy{}
			if err := json.Unmarshal(raw, pol); err != nil {
				t.Fatal(err)
			}
			in.Policies = append(in.Policies, pol)
		}
	}
	id := identify.New(policy.Static{Idx: policy.Build(in, policy.Options{DefaultNamespace: "dns"})}, nil)
	sink := &loggedClients{}
	collector := querylog.NewAsync(sink, 0, 0, 0, nil)
	chain := pipeline.MustNew(id, refuseAll{})
	chain.Observe(&logstage.Observer{Node: "n", Collector: collector, Decide: id.Decide})
	for _, client := range []string{"192.0.2.20", "192.0.2.21"} {
		q := new(dns.Msg)
		q.SetQuestion("www.example.test.", dns.TypeA)
		if _, err := chain.Serve(&pipeline.Request{Msg: q, Client: pipeline.Client{Addr: netip.AddrPortFrom(netip.MustParseAddr(client), 5353)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := collector.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(sink.clients) != 1 || sink.clients[0] != "192.0.2.21" {
		t.Fatalf("logged clients %v, want only 192.0.2.21", sink.clients)
	}
}

// refuseAll answers every query as the control stage would.
type refuseAll struct{}

func (refuseAll) Name() string { return "control" }
func (refuseAll) Serve(req *pipeline.Request, _ pipeline.Next) (*pipeline.Response, error) {
	return pipeline.Reply(req, dns.RcodeRefused, pipeline.StatusRefusedACL), nil
}

// loggedClients keeps the client of every stored event; read it after the
// collector closed.
type loggedClients struct{ clients []string }

func (*loggedClients) Name() string { return "clients" }
func (*loggedClients) Open(context.Context, json.RawMessage, prometheus.Registerer) error {
	return nil
}
func (*loggedClients) Flush(context.Context) error { return nil }
func (*loggedClients) Close() error                { return nil }
func (s *loggedClients) Write(batch []*querylog.Event) error {
	for _, ev := range batch {
		s.clients = append(s.clients, ev.Client.String())
	}
	return nil
}

func TestAdGuardOfflineStrictAndPartial(t *testing.T) {
	for _, input := range []string{
		"filtering: {filtering_enabled: yes}",
		"dns: {filtering_enabled: true}\nfiltering: {filtering_enabled: false}",
		"filters: [{id: 1, url: 'https://one.test/list'}, {id: 1, url: 'https://two.test/list'}]",
		"clients: [{name: a, ids: [192.0.2.1]}, {name: b, ids: [192.0.2.1/32]}]",
		"clients: [{name: a}, {name: a}]",
		"filtering: {blocked_response_ttl: -1}",
		"filtering: {rewrites: [{domain: X.test, answer: 192.0.2.1}, {domain: x.test., answer: 192.0.2.2}]}",
	} {
		p, err := PreviewAdGuard(t.Context(), OfflineRequest{}, strings.NewReader(input))
		if err == nil {
			t.Fatalf("accepted malformed/ambiguous input: %s %+v", input, p)
		}
	}
	p, err := PreviewAdGuard(t.Context(), OfflineRequest{}, strings.NewReader("dns: {upstream_dns: [192.0.2.1, 192.0.2.2], upstream_mode: fastest_addr}\nfiltering: {rewrites: [{domain: host.test, answer: 192.0.2.3}]}"))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Settings) != 0 || len(p.Zones) != 0 || !strings.Contains(strings.Join(p.Warnings, " "), "entire upstream group is omitted") {
		t.Fatal("unsupported upstream/local semantics silently approximated")
	}
}
