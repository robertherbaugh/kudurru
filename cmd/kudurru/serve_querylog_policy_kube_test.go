package main

import (
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/miekg/dns"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/robertherbaugh/kudurru/api/runtimekinds"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
)

// TestRunServeKubeQuerylogPolicyExclusion: on the Kubernetes runtime, which
// reads the live policy index instead of a captured publication, a policy
// with queryLog: false keeps its client out of the query log for a forwarded
// name, an ANY query refused before identification and a dnstap message.
func TestRunServeKubeQuerylogPolicyExclusion(t *testing.T) {
	control := &envtest.Environment{BinaryAssetsDirectory: mountedKubeTestAssets(t), CRDDirectoryPaths: []string{"../../deploy/kustomize/crd/bases"}, ErrorIfCRDPathMissing: true}
	control.ControlPlane.GetAPIServer().Configure().Set("advertise-address", "127.0.0.1").Set("endpoint-reconciler-type", "none")
	actual, err := control.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := control.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme, err := runtimekinds.NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	admin, err := client.New(actual, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	var namespace corev1.Namespace
	if err := admin.Get(t.Context(), client.ObjectKey{Name: "kube-system"}, &namespace); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(actual.Host)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	if proxy.Transport, err = rest.TransportFor(actual); err != nil {
		t.Fatal(err)
	}
	gate := httptest.NewServer(proxy)
	t.Cleanup(gate.Close)
	for _, obj := range queryLogPolicyObjects() {
		if err := admin.Create(t.Context(), obj.(client.Object)); err != nil {
			t.Fatal(err)
		}
	}

	cfg := offlineServeConfig(t, gate.URL)
	cfg.Store.Kube.ExpectedClusterID = string(namespace.UID)
	cfg.Store.Kube.StartupTimeout = config.Duration(5 * time.Second)
	cfg.DNSSEC.Enabled = false
	cfg.RateLimit.Enabled = false
	cfg.Querylog.Enabled = true
	cfg.Querylog.Exclude.SUDN = false
	listen := offlineFreeAddress(t, "tcp")
	cfg.Listeners.Dnstap = []config.DnstapListener{{Address: "tcp:" + listen, AllowFrom: []string{"127.0.0.1"}, UnforwardedIdentities: []string{"edge-1"}}}
	cfg.Upstreams.Groups = map[string]config.UpstreamGroup{"default": {Servers: []string{sinkUpstream(t, net.IPv4(192, 0, 2, 96))}, Strategy: "strict", Timeout: config.Duration(4 * time.Second)}}
	// The shared-settings refresh takes these from the environment.
	t.Setenv("KUDURRU_QUERYLOG__ENABLED", "true")
	t.Setenv("KUDURRU_QUERYLOG__EXCLUDE__SUDN", "false")
	t.Setenv("KUDURRU_DNSSEC__ENABLED", "false")
	t.Setenv("KUDURRU_RATELIMIT__ENABLED", "false")
	startStaticMount(t, cfg)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	base := "http://" + cfg.Listeners.API.Address + api.BasePath
	tsigMountAwaitRead(t, c, base+"/auth/status", nil)
	inventoryLogin(t, c, base, "offline-test-password-1")
	logged := func() []string {
		t.Helper()
		var out api.QueriesBody
		mountedFactorRequest(t, c, base, http.MethodGet, "/queries?limit=100", "", nil, http.StatusOK, &out)
		var rows []string
		for _, row := range out.Queries {
			rows = append(rows, row.Client.IP+" "+row.Domain)
		}
		slices.Sort(rows)
		return rows
	}
	server := cfg.Listeners.DNS[0].Address
	for _, from := range []string{policyExcluded, policyInHours, policyOverride, policyLogged} {
		queryFrom(t, server, from, 0, "forwarded.example.", dns.TypeA)
		queryFrom(t, server, from, 0, "any.example.", dns.TypeANY)
	}
	sendAnswers(t, listen, "edge-1", "edge.example.", 41000, time.Now(), policyExcluded, policyInHours, policyOverride, policyLogged)
	want := []string{
		policyLogged + " any.example", policyLogged + " edge.example", policyLogged + " forwarded.example",
		policyOverride + " any.example", policyOverride + " edge.example", policyOverride + " forwarded.example",
	}
	deadline := time.Now().Add(20 * time.Second)
	for len(logged()) < len(want) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if got := logged(); !slices.Equal(got, want) {
		t.Fatalf("logged %v, want %v", got, want)
	}
}
