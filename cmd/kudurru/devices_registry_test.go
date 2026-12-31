package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/runtimekinds"
	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/cluster"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/policy/devicetest"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/localdb"
	"github.com/robertherbaugh/kudurru/internal/store/memory"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

// registryStore is the memory store as a Kubernetes API of cluster id. While away it
// delivers nothing, and lose drops the deletions, as a broken watch does.
type registryStore struct {
	*memory.Store
	id   string
	away atomic.Bool
	lose atomic.Bool
}

func (s *registryStore) Info() store.Info { return store.Info{Driver: "kube", ClusterID: s.id} }

func (s *registryStore) Watch(ctx context.Context, kind store.Kind, o store.WatchOptions) (store.Watcher, error) {
	if s.away.Load() {
		return nil, errors.New("connection refused")
	}
	w, err := s.Store.Watch(ctx, kind, o)
	if err != nil || !s.lose.Load() || kind != devicev1.KindDevice {
		return w, err
	}
	out := make(chan store.Event)
	go func() {
		defer close(out)
		for ev := range w.ResultChan() {
			if ev.Type != store.Deleted {
				out <- ev
			}
		}
	}()
	return lossyWatcher{w, out}, nil
}

type lossyWatcher struct {
	store.Watcher
	out chan store.Event
}

func (w lossyWatcher) ResultChan() <-chan store.Event { return w.out }

type noRecorder struct{}

func (noRecorder) Record(context.Context, audit.Event) error { return nil }

type registryNode struct {
	*kubeDevices
	source policy.Source
}

const registryCluster = "0b1c2d3e-0000-4000-8000-000000000001"

func registryConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Devices.Enabled, cfg.Devices.DefaultGroup = true, "default/default"
	cfg.Devices.Endpoints = []config.DeviceEndpoint{{ID: "home", DNS: "https://dns.example.test:8443/dns-query", Scope: "lan"}}
	return cfg
}

// startRegistry is a replica with a real zone cache and policy index.
func startRegistry(t *testing.T, st *registryStore, mutate func(*kubeDevicesOptions)) registryNode {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	cache, err := zonecache.New(st.Store, zonecache.Options{Debounce: time.Millisecond, Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Register(policy.Builder(policy.Options{DevicesInput: kubeDevicesInput}, log)); err != nil {
		t.Fatal(err)
	}
	scheme, err := runtimekinds.NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	cfg := registryConfig()
	o := kubeDevicesOptions{
		Store: st, Scheme: scheme, Cache: cache, Recorder: noRecorder{}, Membership: cluster.Self{Name: "kudurru-0"},
		Settings: func() *config.Config { return cfg }, Pins: []string{"sha256/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}, Namespace: "default", Node: "kudurru-0",
		ExpectedClusterID: registryCluster, StartupTimeout: time.Hour, MaxAge: time.Hour, Collect: time.Millisecond, Saving: 5 * time.Millisecond, Logger: log,
	}
	if mutate != nil {
		mutate(&o)
	}
	n := registryNode{newKubeDevices(o), policy.Source{Cache: cache}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{}, 2)
	go func() { _ = cache.Start(ctx); done <- struct{}{} }()
	go func() { _ = n.Serve(ctx); done <- struct{}{} }()
	n.Apply(nil)
	t.Cleanup(func() { cancel(); <-done; <-done })
	return n
}

func (n registryNode) answer(t *testing.T, wire string) pipeline.DeviceDenial {
	t.Helper()
	_, denied := n.source.Index().VerifyDevice(devicetest.Presented(t, wire), time.Now())
	return denied
}

func (n registryNode) becomes(t *testing.T, wire string, want pipeline.DeviceDenial) {
	t.Helper()
	eventually(t, 10*time.Second, "the answer to the device changes", func() bool { return n.answer(t, wire) == want })
}

func newRegistryStore() *registryStore {
	return &registryStore{Store: memory.New(), id: registryCluster}
}

func (s *registryStore) add(t *testing.T, o store.Object) store.Object {
	t.Helper()
	out, err := s.Apply(t.Context(), o, store.ApplyOptions{Manager: store.ManagerAPI})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *registryStore) device(t *testing.T, name string) (*devicev1.Device, string) {
	t.Helper()
	d, wire := devicetest.New(t, name, "default/default", devicecred.FormHeader)
	return s.add(t, d).(*devicev1.Device), wire
}

func registryToken(maxUses int) *devicev1.DeviceToken {
	return &devicev1.DeviceToken{ObjectMeta: metav1.ObjectMeta{Name: devicecred.NewID()}, Spec: devicev1.DeviceTokenSpec{SHA256: devicecred.Hash("kde_x"), Group: "default/default", MaxUses: maxUses}}
}

func TestKubeDevicesFollowTheStore(t *testing.T) {
	st := newRegistryStore()
	first, firstWire := st.device(t, "first")
	n := startRegistry(t, st, func(o *kubeDevicesOptions) { o.Resync = 50 * time.Millisecond })
	n.becomes(t, firstWire, pipeline.DeviceAllowed)
	_, secondWire := st.device(t, "second")
	n.becomes(t, secondWire, pipeline.DeviceAllowed)

	// A token is no reason to build the policy index again.
	_, before, _ := n.registry()
	token := st.add(t, registryToken(1))
	eventually(t, 10*time.Second, "the token is known", func() bool {
		return n.Get(t.Context(), store.KeyOf(token), &devicev1.DeviceToken{}) == nil
	})
	if _, after, _ := n.registry(); after != before {
		t.Fatalf("a token moved the version of the devices from %d to %d", before, after)
	}

	// The watch loses the deletion; the next full list finds it.
	st.lose.Store(true)
	time.Sleep(100 * time.Millisecond)
	if err := st.Delete(t.Context(), store.KeyOf(first), store.DeleteOptions{Manager: store.ManagerAPI}); err != nil {
		t.Fatal(err)
	}
	n.becomes(t, firstWire, pipeline.DeviceUnknown)
	if n.answer(t, secondWire) != pipeline.DeviceAllowed {
		t.Fatal("the other device went with it")
	}
}

// A replay of the informer that is older than a write of this replica takes nothing back.
func TestKubeDevicesKeepTheirOwnWrites(t *testing.T) {
	st := newRegistryStore()
	st.away.Store(true)
	k := startRegistry(t, st, nil).kubeDevices
	d, _ := devicetest.New(t, "own", "default/default", devicecred.FormHeader)
	d.UID, d.ResourceVersion = "u1", "200"
	k.fold(d)
	k.mu.Lock()
	k.pass++
	k.mu.Unlock()
	k.sweep(devicev1.KindDevice, "150", true)
	if len(k.Served()) != 1 {
		t.Fatal("an older replay removed the new device")
	}
	old := d.DeepCopy()
	old.ResourceVersion, old.Spec.State = "120", devicev1.StateDisabled
	k.fold(old)
	if got := k.Served()[0]; got.ResourceVersion != "200" {
		t.Fatal("an older event replaced the device:", got.ResourceVersion)
	}
	k.remove(store.KeyOf(d), "u1")
	k.fold(d) // the event of the creation arrives late
	if len(k.Served()) != 0 {
		t.Fatal("a removed device came back")
	}
	k.fold(func() *devicev1.Device { again := d.DeepCopy(); again.UID = "u2"; return again }())
	k.mu.Lock()
	k.pass++
	k.mu.Unlock()
	k.sweep(devicev1.KindDevice, "300", true)
	if len(k.Served()) != 0 {
		t.Fatal("the replay does not have the device, and it is still served")
	}
}

func TestKubeDevicesSavedRegistry(t *testing.T) {
	st := newRegistryStore()
	d, wire := st.device(t, "kept")
	st.add(t, registryToken(1))
	open := func(t *testing.T) *localdb.SnapshotStore {
		db, err := localdb.OpenSnapshotStore(t.Context(), filepath.Join(t.TempDir(), localdb.FileName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	db := open(t)
	n := startRegistry(t, st, func(o *kubeDevicesOptions) { o.Blobs = db })
	n.becomes(t, wire, pipeline.DeviceAllowed)
	var blob localdb.Blob
	eventually(t, 10*time.Second, "the registry is saved", func() bool {
		got, err := db.GetBlob(t.Context(), kubeDevicesBlob)
		blob = got
		return err == nil
	})
	if strings.Contains(string(blob.Data), wire) || !strings.Contains(string(blob.Data), d.Spec.Credentials[0].SHA256) || strings.Contains(string(blob.Data), "DeviceToken") {
		t.Fatalf("the saved registry holds the wrong things: %s", blob.Data)
	}

	away := newRegistryStore()
	away.away.Store(true)
	cases := map[string]struct {
		blobs func(t *testing.T) localdb.BlobStore
		set   func(*kubeDevicesOptions)
		want  pipeline.DeviceDenial
	}{
		"used":            {want: pipeline.DeviceAllowed},
		"another cluster": {set: func(o *kubeDevicesOptions) { o.ExpectedClusterID = "another" }, want: pipeline.DeviceUnavailable},
		"no pin":          {set: func(o *kubeDevicesOptions) { o.ExpectedClusterID = "" }, want: pipeline.DeviceUnavailable},
		"too old": {set: func(o *kubeDevicesOptions) {
			o.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
		}, want: pipeline.DeviceUnavailable},
		"none": {blobs: func(t *testing.T) localdb.BlobStore { return open(t) }, want: pipeline.DeviceUnavailable},
		"damaged": {blobs: func(t *testing.T) localdb.BlobStore {
			db := open(t)
			if err := db.PutBlob(t.Context(), kubeDevicesBlob, blob.Data[:len(blob.Data)/2]); err != nil {
				t.Fatal(err)
			}
			return db
		}, want: pipeline.DeviceUnavailable},
		"becomes too old": {set: func(o *kubeDevicesOptions) { o.MaxAge = 1500 * time.Millisecond }, want: pipeline.DeviceUnavailable},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			n := startRegistry(t, away, func(o *kubeDevicesOptions) {
				o.Blobs, o.StartupTimeout = db, 50*time.Millisecond
				if c.blobs != nil {
					o.Blobs = c.blobs(t)
				}
				if c.set != nil {
					c.set(o)
				}
			})
			if ready, why := n.Ready(); ready || len(why) != 1 {
				t.Fatal("ready before the devices are known")
			}
			eventually(t, 10*time.Second, "ready", func() bool { ready, _ := n.Ready(); return ready })
			n.becomes(t, wire, c.want)
			err := n.Run(t.Context(), devices.Command{Verbs: []string{"write"}}, func(context.Context, devices.Tx) error { return errors.New("ran") })
			var problem *api.Error
			if !errors.As(err, &problem) || problem.Status != 503 {
				t.Fatal("a command on a saved registry:", err)
			}
		})
	}
	t.Run("confirmed later", func(t *testing.T) {
		// Nothing changed for longer than the maximum age, but the API was there.
		k := newKubeDevices(kubeDevicesOptions{Store: away, Cache: n.o.Cache, Blobs: db, Recorder: noRecorder{}, ExpectedClusterID: registryCluster, MaxAge: time.Hour,
			Now: func() time.Time { return time.Now().Add(90 * time.Minute) }, Logger: slog.New(slog.DiscardHandler)})
		if _, err := k.load(t.Context()); err == nil {
			t.Fatal("too old and used")
		}
		confirm := []byte(`{"sha256":"` + digestOf(blob.Data) + `","confirmedAt":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`)
		if err := db.PutBlob(t.Context(), kubeDevicesConfirmedBlob, confirm); err != nil {
			t.Fatal(err)
		}
		if _, err := k.load(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestKubeDevicesDefaultGroup(t *testing.T) {
	st := newRegistryStore()
	n := startRegistry(t, st, func(o *kubeDevicesOptions) { o.Namespace = "names" })
	group := func() string {
		cfg, err := n.Settings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Devices.DefaultGroup
	}
	if got := group(); got != "names/default" {
		t.Fatalf("default group %q, want that of the release namespace", got)
	}
	n.o.Settings().Devices.DefaultGroup = "names/laptops"
	if got := group(); got != "names/laptops" {
		t.Fatal("a configured group was replaced:", got)
	}
	n.o.Settings().Devices.DefaultGroup = "default/default"
	st.add(t, &public.ClientGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "default"}})
	eventually(t, 10*time.Second, "an existing group is used", func() bool { return group() == "default/default" })
}

// Another replica changes the token between the read and the write of a command.
func TestKubeDevicesConflict(t *testing.T) {
	st := newRegistryStore()
	token := st.add(t, registryToken(0)).(*devicev1.DeviceToken)
	n := startRegistry(t, st, nil)
	eventually(t, 10*time.Second, "live", func() bool { ready, _ := n.Ready(); return ready })
	runs := 0
	spend := func(ctx context.Context, tx devices.Tx) error {
		runs++
		var have devicev1.DeviceToken
		if err := tx.Get(ctx, store.KeyOf(token), &have); err != nil {
			return err
		}
		if runs == 1 {
			other := have.DeepCopy()
			other.Spec.Uses++
			if _, err := st.Apply(ctx, other, store.ApplyOptions{Manager: store.ManagerAPI}); err != nil {
				t.Fatal(err)
			}
		}
		next := have.DeepCopy()
		next.Spec.Uses++
		_, err := tx.Apply(ctx, next, store.ApplyOptions{Manager: store.ManagerAPI, ExpectedResourceVersion: have.ResourceVersion})
		return err
	}
	if err := n.Run(t.Context(), devices.Command{}, spend); err != nil || runs != 2 {
		t.Fatalf("runs %d, error %v", runs, err)
	}
	var stored devicev1.DeviceToken
	if err := st.Get(t.Context(), store.KeyOf(token), &stored); err != nil || stored.Spec.Uses != 2 {
		t.Fatal("a use was lost:", stored.Spec.Uses, err)
	}
	runs = 0
	err := n.Run(t.Context(), devices.Command{}, func(ctx context.Context, tx devices.Tx) error {
		runs++
		_, err := tx.Apply(ctx, stored.DeepCopy(), store.ApplyOptions{Manager: store.ManagerAPI, ExpectedResourceVersion: "1"})
		return err
	})
	if !errors.Is(err, store.ErrConflict) || runs != kubeDeviceAttempts {
		t.Fatalf("runs %d, error %v", runs, err)
	}
}

// Seats that another replica took a moment ago count when the license is almost full.
func TestKubeDevicesCountSeats(t *testing.T) {
	st := newRegistryStore()
	st.device(t, "known")
	n := startRegistry(t, st, nil)
	eventually(t, 10*time.Second, "loaded", func() bool { return len(n.Served()) == 1 })
	tx := &kubeDeviceTx{k: n.kubeDevices}
	if _, err := tx.List(t.Context(), devicev1.KindDevice, store.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	st.device(t, "elsewhere")
	own, _ := devicetest.New(t, "own", "default/default", devicecred.FormHeader)
	if _, err := tx.Apply(t.Context(), own, store.ApplyOptions{Manager: store.ManagerAPI, CreateOnly: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := tx.CountSeats(t.Context(), 2); err != nil || got != 3 {
		t.Fatalf("%d seats, error %v; want known, elsewhere and own", got, err)
	}
}
