package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/license"
)

// endpointMount is one API server with zone "direct" and DNSEndpoint "direct"
// (web.direct.example A 192.0.2.30), and the configuration of a node that reads
// it with externalDNS.crd.enabled. No license key is set.
type endpointMount struct {
	admin    client.Client
	resource dynamic.ResourceInterface
	source   *unstructured.Unstructured
	cfg      *config.Config
}

func newEndpointMount(t *testing.T) endpointMount {
	t.Helper()
	control := &envtest.Environment{BinaryAssetsDirectory: mountedKubeTestAssets(t), CRDDirectoryPaths: []string{"../../deploy/kustomize/crd/bases", "../../ee/integration/externaldns/testdata"}, ErrorIfCRDPathMissing: true}
	control.ControlPlane.GetAPIServer().Configure().Set("advertise-address", "127.0.0.1").Set("endpoint-reconciler-type", "none")
	t.Cleanup(func() {
		if err := control.Stop(); err != nil {
			t.Error(err)
		}
	})
	restConfig, err := control.Start()
	if err != nil {
		t.Fatal(err)
	}

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := coordinationv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := public.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	admin, err := client.New(restConfig, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	var identity corev1.Namespace
	if err := admin.Get(t.Context(), client.ObjectKey{Name: "kube-system"}, &identity); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(restConfig.Host)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport, err = rest.TransportFor(restConfig)
	if err != nil {
		t.Fatal(err)
	}
	gate := httptest.NewServer(proxy)
	t.Cleanup(gate.Close)
	t.Setenv(license.EnvKey, "")
	t.Setenv(license.EnvKeyFile, "")
	cfg := offlineServeConfig(t, gate.URL)
	cfg.Node.Name = "endpoint-mounted"
	cfg.Store.Kube.ExpectedClusterID = string(identity.UID)
	cfg.Store.Kube.StartupTimeout = config.Duration(5 * time.Second)
	cfg.ExternalDNS.CRD.Enabled = true
	cfg.ExternalDNS.CRD.Namespace = "default"
	cfg.Blocking.Enabled = false
	cfg.DNSSEC.Enabled = false
	sourceConfig, err := json.Marshal(map[string]any{"store": map[string]any{"driver": "kube"}, "externalDNS": cfg.ExternalDNS, "blocking": map[string]any{"enabled": false}, "dnssec": map[string]any{"enabled": false}})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Source = filepath.Join(t.TempDir(), "kudurru.json")
	if err := os.WriteFile(cfg.Source, sourceConfig, 0600); err != nil {
		t.Fatal(err)
	}
	zone := &public.DNSZone{ObjectMeta: metav1.ObjectMeta{Name: "direct"}, Spec: public.DNSZoneSpec{ZoneName: "direct.example.", Type: public.ZoneTypePrimary, Nameservers: []string{"ns.direct.example."}}}
	if err := admin.Create(t.Context(), zone); err != nil {
		t.Fatal(err)
	}
	dyn, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		t.Fatal(err)
	}
	resource := dyn.Resource(schema.GroupVersionResource{Group: "externaldns.k8s.io", Version: "v1alpha1", Resource: "dnsendpoints"}).Namespace("default")
	source, err := resource.Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "externaldns.k8s.io/v1alpha1", "kind": "DNSEndpoint", "metadata": map[string]any{"name": "direct", "namespace": "default"},
		"spec": map[string]any{"endpoints": []any{map[string]any{"dnsName": "web.direct.example", "recordType": "A", "recordTTL": int64(30), "targets": []any{"192.0.2.30"}}}},
	}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return endpointMount{admin: admin, resource: resource, source: source, cfg: cfg}
}

// query waits until name has the A record want, or does not exist when want is
// empty.
func (m endpointMount) query(t *testing.T, name, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		q := new(dns.Msg)
		q.SetQuestion(name, dns.TypeA)
		answer, _, err := (&dns.Client{Net: "udp", Timeout: time.Second}).ExchangeContext(t.Context(), q, m.cfg.Listeners.DNS[0].Address)
		if err == nil && answer.Authoritative {
			if want == "" && answer.Rcode == dns.RcodeNameError {
				return
			}
			if len(answer.Answer) == 1 {
				if a, ok := answer.Answer[0].(*dns.A); ok && a.A.String() == want {
					return
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("mounted DNS did not converge", name, want)
}

// derived lists the record sets the DNSEndpoint source wrote.
func (m endpointMount) derived(t *testing.T) []public.DNSRecordSet {
	t.Helper()
	var records public.DNSRecordSetList
	if err := m.admin.List(t.Context(), &records, client.InNamespace("default"), client.MatchingLabels{"externaldns.kudurru.io/source": "crd"}); err != nil {
		t.Fatal(err)
	}
	return records.Items
}

// setTarget changes the address in the DNSEndpoint.
func (m endpointMount) setTarget(t *testing.T, target string) {
	t.Helper()
	source, err := m.resource.Get(t.Context(), "direct", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedSlice(source.Object, []any{map[string]any{"dnsName": "web.direct.example", "recordType": "A", "recordTTL": int64(30), "targets": []any{target}}}, "spec", "endpoints"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.resource.Update(t.Context(), source, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// awaitLeader waits until the mounted node leads, which is when the DNSEndpoint
// source runs, and then gives a licensed source ample time to write.
func (m endpointMount) awaitLeader(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var lease coordinationv1.Lease
		err := m.admin.Get(t.Context(), client.ObjectKey{Namespace: "default", Name: "kudurru-controller"}, &lease)
		if err == nil && lease.Spec.HolderIdentity != nil && *lease.Spec.HolderIdentity == m.cfg.Node.Name {
			time.Sleep(3 * time.Second)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the node did not become the leader", m.cfg.Node.Name)
}

func TestRunServeDirectDNSEndpointDNSRestartAndDeletion(t *testing.T) {
	m := newEndpointMount(t)
	resource, source := m.resource, m.source
	sign := trustTestKey(t)
	t.Setenv(license.EnvKey, sign(license.Claims{Plan: license.PlanPersonal, Nodes: 3, Features: []license.Feature{license.FeatureIntegrations}}))
	const web = "web.direct.example."
	stop := startStaticMount(t, m.cfg)
	m.query(t, web, "192.0.2.30")
	before, err := resource.Get(t.Context(), "direct", metav1.GetOptions{})
	if err != nil || before.GetResourceVersion() != source.GetResourceVersion() {
		t.Fatal("mounted controller changed source", err)
	}
	stop()
	_ = startStaticMount(t, m.cfg)
	m.query(t, web, "192.0.2.30")
	m.setTarget(t, "192.0.2.31")
	m.query(t, web, "192.0.2.31")
	if err := resource.Delete(t.Context(), "direct", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	m.query(t, web, "")
	if left := m.derived(t); len(left) != 0 {
		t.Fatal("deleted source left generated children", len(left))
	}
}

// externalDNS.crd.enabled without a valid license leaves the DNSEndpoint source
// inactive and never stops the node: it starts, answers its own records and
// keeps answering the records derived while it was licensed (#307, D449).
func TestRunServeDirectDNSEndpointWithoutLicense(t *testing.T) {
	m := newEndpointMount(t)
	native := &public.DNSRecordSet{ObjectMeta: metav1.ObjectMeta{Name: "native", Namespace: "default"}, Spec: public.DNSRecordSetSpec{
		ZoneRef: public.ObjectRef{Name: "direct"}, Endpoints: []public.Endpoint{{DNSName: "native.direct.example.", RecordType: "A", Targets: []string{"192.0.2.40"}}},
	}}
	if err := m.admin.Create(t.Context(), native); err != nil {
		t.Fatal(err)
	}
	const web, own = "web.direct.example.", "native.direct.example."
	sign := trustTestKey(t)
	claims := license.Claims{Plan: license.PlanPersonal, Nodes: 3, Features: []license.Feature{license.FeatureIntegrations}}
	valid := sign(claims)
	now := time.Now()
	claims.IssuedAt, claims.ExpiresAt = now.AddDate(-1, 0, 0).Unix(), now.Add(-license.Grace-24*time.Hour).Unix()
	expired := sign(claims)

	for _, tc := range []struct{ name, key string }{{"none", ""}, {"invalid", "not-a-license-key"}, {"expired", expired}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(license.EnvKey, tc.key)
			m.cfg.Node.Name = "endpoint-" + tc.name
			stop := startStaticMount(t, m.cfg)
			m.query(t, own, "192.0.2.40")
			m.awaitLeader(t)
			if got := m.derived(t); len(got) != 0 {
				t.Fatal("the unlicensed source wrote records", len(got))
			}
			m.query(t, web, "")
			stop()
		})
	}
	t.Run("restart after a lapse", func(t *testing.T) {
		t.Setenv(license.EnvKey, valid)
		m.cfg.Node.Name = "endpoint-licensed"
		stop := startStaticMount(t, m.cfg)
		m.query(t, web, "192.0.2.30")
		stop()

		t.Setenv(license.EnvKey, expired)
		m.cfg.Node.Name = "endpoint-lapsed"
		_ = startStaticMount(t, m.cfg)
		m.query(t, web, "192.0.2.30")
		m.setTarget(t, "192.0.2.31")
		m.awaitLeader(t)
		if got := m.derived(t); len(got) != 1 || got[0].Spec.Endpoints[0].Targets[0] != "192.0.2.30" {
			t.Fatal("the lapse changed the derived records", len(got))
		}
		m.query(t, web, "192.0.2.30")
		m.query(t, own, "192.0.2.40")
	})
}
