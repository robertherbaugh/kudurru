package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/runtimekinds"
	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/kube"
)

// devicesCluster is a Kubernetes API behind a gate that a test can close or bend.
type devicesCluster struct {
	t     *testing.T
	url   string
	id    string
	admin client.Client
	// gate sees every request before the API and reports whether it answered itself.
	gate atomic.Pointer[func(w http.ResponseWriter, r *http.Request, forward http.Handler) bool]
}

const devicesNamespace = "default" // kube.PodNamespace outside of a pod

func startDevicesCluster(t *testing.T) *devicesCluster {
	t.Helper()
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
	c := &devicesCluster{t: t}
	if c.admin, err = client.New(actual, client.Options{Scheme: scheme}); err != nil {
		t.Fatal(err)
	}
	var system corev1.Namespace
	if err := c.admin.Get(t.Context(), client.ObjectKey{Name: "kube-system"}, &system); err != nil {
		t.Fatal(err)
	}
	c.id = string(system.UID)
	for _, o := range []client.Object{
		&public.DNSZone{ObjectMeta: metav1.ObjectMeta{Name: "devices-test"}, Spec: public.DNSZoneSpec{ZoneName: devicesZone, Type: public.ZoneTypePrimary,
			SOA: &public.SOASpec{MName: "ns1." + devicesZone, RName: "hostmaster." + devicesZone}}},
		&public.DNSRecordSet{ObjectMeta: metav1.ObjectMeta{Name: "www-devices-test", Namespace: devicesNamespace}, Spec: public.DNSRecordSetSpec{
			ZoneRef:   public.ObjectRef{Name: "devices-test"},
			Endpoints: []public.Endpoint{{DNSName: strings.TrimSuffix(devicesName, "."), RecordType: "A", Targets: []string{devicesAddress}, RecordTTL: 60}}}},
	} {
		if err := c.admin.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	target, err := url.Parse(actual.Host)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	if proxy.Transport, err = rest.TransportFor(actual); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gate := c.gate.Load(); gate != nil && (*gate)(w, r, proxy) {
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	c.url = server.URL
	return c
}

// bend installs a gate; nil opens the API again.
func (c *devicesCluster) bend(gate func(w http.ResponseWriter, r *http.Request, forward http.Handler) bool) {
	if gate == nil {
		c.gate.Store(nil)
		return
	}
	c.gate.Store(&gate)
}

// hangUp ends a request without an answer, as a network failure does.
func hangUp(w http.ResponseWriter) bool {
	if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
		_ = conn.Close()
	}
	return true
}

func (c *devicesCluster) config(node string) *config.Config {
	c.t.Helper()
	cfg := offlineServeConfig(c.t, c.url)
	cfg.Node.Name = node
	cfg.Store.Kube.ExpectedClusterID = c.id
	cfg.Store.Kube.StartupTimeout = config.Duration(5 * time.Second)
	cfg.Listeners.DNS[0].Protocols = []string{"udp", "tcp"}
	cfg.Listeners.Devices.Address = offlineFreeAddress(c.t, "tcp")
	cfg.Listeners.Metrics.Address = offlineFreeAddress(c.t, "tcp")
	cfg.Listeners.Internal.Address = offlineFreeAddress(c.t, "tcp")
	// The settings of the cluster come from the file that the chart writes.
	cfg.Source = filepath.Join(c.t.TempDir(), "kudurru.yaml")
	c.settings(cfg, "enabled: false")
	return cfg
}

func (c *devicesCluster) settings(cfg *config.Config, devices string) {
	c.t.Helper()
	data := "blocking: {enabled: false}\ndnssec: {enabled: false}\ncache: {maxEntries: 0}\ncontrol: {allowedNetworks: [127.0.0.0/8, \"::1/128\"]}\ndevices: {" + devices + "}\n"
	if err := os.WriteFile(cfg.Source, []byte(data), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func kubeDevicesOn(cfg *config.Config) string {
	return "enabled: true, endpoints: [{id: home, scope: lan, dns: \"https://" + cfg.Listeners.Devices.Address + deviceproto.DNSPath + "\"}]"
}

func (c *devicesCluster) secret(kind, id string) (sec corev1.Secret, found bool) {
	c.t.Helper()
	err := c.admin.Get(c.t.Context(), client.ObjectKey{Namespace: devicesNamespace, Name: kube.InternalSecretName(store.Kind(kind), "", id)}, &sec)
	if client.IgnoreNotFound(err) != nil {
		c.t.Fatal(err)
	}
	return sec, err == nil
}

func (c *devicesCluster) token(id string) (out devicev1.DeviceToken) {
	c.t.Helper()
	sec, found := c.secret(devicev1.KindDeviceToken, id)
	if !found {
		c.t.Fatal("no Secret of token", id)
	}
	if err := json.Unmarshal(sec.Data[kube.InternalObjectKey], &out); err != nil {
		c.t.Fatal(err)
	}
	return out
}

const kubeDevicesPassword = "offline-test-password-1"

func eventually(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("not within %s: %s", limit, what)
		}
	}
}

func (l *testLaptop) gets(want deviceproto.Refusal) func() bool {
	return func() bool {
		got, err := l.ask(devicesName)
		return err == nil && got.refusal() == want && (want != "" || got.address() == devicesAddress)
	}
}

// Managed devices on Kubernetes: two replicas over one API (dev-docs/device-agent.md 4.2).
func TestRunServeKubeDevices(t *testing.T) {
	cluster := startDevicesCluster(t)
	key := deviceSeatsKey(t, 5)
	first := cluster.config("kudurru-0")
	stop := startLicensedMount(t, first, key)
	admin := newDeviceAdmin(t, first.Listeners.API.Address, kubeDevicesPassword)
	cluster.settings(first, kubeDevicesOn(first)) // as an upgrade of the release does it
	setup := admin.awaitListener(api.DeviceListenerListening)
	if setup.Instance != cluster.id {
		t.Fatalf("instance %q, want the cluster ID", setup.Instance)
	}
	awaitDeviceZone(t, first.Listeners.DNS[0].Address)
	second := cluster.config("kudurru-1")
	cluster.settings(second, kubeDevicesOn(first))
	startLicensedMount(t, second, key)
	other := "https://" + second.Listeners.Devices.Address

	token := admin.token(map[string]any{"maxUses": 10})
	laptop := newLaptop(t, token.Link, "bobs-laptop").enroll()
	tag := laptop.resolves().tag // at once, on the replica that took the request
	if cfg, _ := laptop.getConfig(); cfg.Tag != tag || tag != laptop.config.Tag {
		t.Fatalf("config tags differ: enrollment %q, config %q, answer %q", laptop.config.Tag, cfg.Tag, tag)
	}
	eventually(t, 10*time.Second, "the other replica serves the device", laptop.at(other).gets(""))

	t.Run("repeated request", func(t *testing.T) {
		if got := laptop.enrollOnce(); got.status != http.StatusOK {
			t.Fatal(got.status, string(got.body))
		}
		if used := cluster.token(token.ID).Spec.Uses; used != 1 {
			t.Fatal("the repeated request took a use:", used)
		}
	})
	t.Run("crash between the writes", func(t *testing.T) {
		l := newLaptop(t, token.Link, "alices-laptop")
		cluster.bend(func(w http.ResponseWriter, r *http.Request, _ http.Handler) bool {
			return r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/secrets") && hangUp(w)
		})
		got := l.enrollOnce()
		cluster.bend(nil)
		if got.status != http.StatusServiceUnavailable {
			t.Fatal(got.status, string(got.body))
		}
		if tok := cluster.token(token.ID); tok.Spec.Uses != 2 || tok.Spec.LastDevice != l.id {
			t.Fatalf("the token was not written first: %+v", tok.Spec)
		}
		if _, stored := cluster.secret(devicev1.KindDevice, l.id); stored {
			t.Fatal("the gate let the device through")
		}
		l.enroll().resolves()
		if tok := cluster.token(token.ID); tok.Spec.Uses != 2 {
			t.Fatal("the completed request took a second use:", tok.Spec.Uses)
		}
	})
	t.Run("lost answer of the API", func(t *testing.T) {
		l := newLaptop(t, token.Link, "carols-laptop")
		cluster.bend(func(w http.ResponseWriter, r *http.Request, forward http.Handler) bool {
			if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/secrets") {
				return false
			}
			forward.ServeHTTP(httptest.NewRecorder(), r)
			return hangUp(w)
		})
		got := l.enrollOnce()
		cluster.bend(nil)
		if got.status != http.StatusServiceUnavailable {
			t.Fatal(got.status, string(got.body))
		}
		l.enroll().resolves()
		if tok := cluster.token(token.ID); tok.Spec.Uses != 3 || len(admin.devices().Items) != 3 {
			t.Fatalf("uses %d, devices %d", tok.Spec.Uses, len(admin.devices().Items))
		}
	})
	t.Run("two replicas write one token", func(t *testing.T) {
		// One after another at once: the second replica has not seen the first one's
		// device when it decides about the next.
		allowed := 0
		own := "https://" + first.Listeners.Devices.Address
		for i, base := range []string{own, other, own, other} {
			l := newLaptop(t, token.Link, "racer-"+string(rune('a'+i))).at(base)
			got := l.enrollOnce()
			for end := time.Now().Add(30 * time.Second); got.status == http.StatusServiceUnavailable && time.Now().Before(end); got = l.enrollOnce() {
				time.Sleep(50 * time.Millisecond)
			}
			switch got.status {
			case http.StatusCreated:
				allowed++
				l.resolves()
			case http.StatusPaymentRequired:
			default:
				t.Fatal(got.status, string(got.body))
			}
		}
		if allowed != 2 {
			t.Fatal("5 seats, 3 were taken, and there was room for", allowed)
		}
	})
	t.Run("revoke", func(t *testing.T) {
		admin.await(http.MethodDelete, "/devices/"+laptop.device.ID, nil, http.StatusNoContent, nil)
		laptop.refused(deviceproto.RefusalUnknown)
		eventually(t, 10*time.Second, "the other replica refuses the device", laptop.at(other).gets(deviceproto.RefusalUnknown))
		if _, stored := cluster.secret(devicev1.KindDevice, laptop.device.ID); stored {
			t.Fatal("the Secret is still there")
		}
	})
	// Somebody has edited the Secrets by hand (internal/store/kube, damagedObject).
	t.Run("damaged Secret", func(t *testing.T) {
		damaged := func(name string) *testLaptop {
			l := newLaptop(t, token.Link, name).enroll()
			l.resolves()
			eventually(t, 10*time.Second, "the other replica serves the device", l.at(other).gets(""))
			sec, _ := cluster.secret(devicev1.KindDevice, l.device.ID)
			sec.Data[kube.InternalObjectKey] = []byte("{oops")
			if err := cluster.admin.Update(t.Context(), &sec); err != nil {
				t.Fatal(err)
			}
			return l
		}
		l := damaged("damaged-1")
		admin.await(http.MethodDelete, "/devices/"+l.device.ID, nil, http.StatusNoContent, nil)
		l.refused(deviceproto.RefusalUnknown)
		eventually(t, 10*time.Second, "the other replica refuses the device", l.at(other).gets(deviceproto.RefusalUnknown))
		l = damaged("damaged-2")
		sec, _ := cluster.secret(devicev1.KindDevice, l.device.ID)
		if err := cluster.admin.Delete(t.Context(), &sec); err != nil {
			t.Fatal(err)
		}
		eventually(t, 10*time.Second, "the device is refused after kubectl delete", l.gets(deviceproto.RefusalUnknown))
		eventually(t, 10*time.Second, "at the other replica as well", l.at(other).gets(deviceproto.RefusalUnknown))
	})
	t.Run("audit", func(t *testing.T) {
		var page struct {
			Items []struct {
				Action string
				Actor  struct{ Kind, Name, ID string }
			}
		}
		admin.await(http.MethodGet, "/audit?limit=200", nil, http.StatusOK, &page)
		seen := map[string]int{}
		for _, e := range page.Items {
			seen[e.Action]++
		}
		for _, action := range []string{"device.enroll", "device.revoke", "device.create", "device.delete", "devicetoken.create"} {
			if seen[action] == 0 {
				t.Errorf("no event %s in %v", action, seen)
			}
		}
	})

	t.Run("license key", func(_ *testing.T) {
		admin.await(http.MethodPut, "/license", map[string]any{"key": "a key"}, http.StatusNotImplemented, nil)
	})

	// The API goes away and the pod starts again (a power cut).
	kept := newLaptop(t, admin.token(map[string]any{}).Link, "last-laptop").enroll()
	kept.resolves()
	stop()
	cluster.bend(func(w http.ResponseWriter, _ *http.Request, _ http.Handler) bool { return hangUp(w) })
	first.Store.Kube.StartupTimeout = config.Duration(500 * time.Millisecond)
	stop = startLicensedMount(t, first, key)
	t.Run("start without the API", func(t *testing.T) {
		kept.transport.CloseIdleConnections()
		eventually(t, 10*time.Second, "the saved device resolves", kept.gets(""))
		laptop.transport.CloseIdleConnections()
		laptop.refused(deviceproto.RefusalUnknown)
		if got := newLaptop(t, token.Link, "too-early").enrollOnce(); got.status != http.StatusServiceUnavailable {
			t.Fatal("an enrollment without a store:", got.status, string(got.body))
		}
		if cfg, got := kept.getConfig(); got.status != http.StatusOK || cfg.Tag != kept.resolves().tag {
			t.Fatal("config from the saved registry:", got.status, string(got.body))
		}
	})
	stop()
	cluster.bend(nil)
	stop = startLicensedMount(t, first, key)
	defer stop()
	kept.transport.CloseIdleConnections()
	eventually(t, 20*time.Second, "the device resolves after the outage", kept.gets(""))
	admin = newDeviceAdmin(t, first.Listeners.API.Address, kubeDevicesPassword)
	admin.await(http.MethodDelete, "/devices/"+kept.device.ID, nil, http.StatusNoContent, nil)
	kept.refused(deviceproto.RefusalUnknown)
}
