package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/cluster"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/rbac"
	"github.com/robertherbaugh/kudurru/internal/servingbuild"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/kube"
	"github.com/robertherbaugh/kudurru/internal/store/localdb"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

const (
	// kubeDevicesInput is the zonecache external input with the policy.DeviceSet, and
	// kubeDevicesVersionInput numbers it, so that a command can wait until this node
	// serves what it wrote.
	kubeDevicesInput        = "devices"
	kubeDevicesVersionInput = "devices.version"

	// kubeDevicesResync is how often the registry is read in full, for a change that the
	// watch lost (dev-docs/device-agent.md 4.2).
	kubeDevicesResync = 10 * time.Minute
	// kubeDevicesRetry is the pause after a watch that ended.
	kubeDevicesRetry = time.Second
	// kubeDevicesCollect folds the events of one burst into one publication.
	kubeDevicesCollect = 20 * time.Millisecond
	// kubeDevicesSaveEvery is the least time between two copies of the registry in
	// local.db, as for the zone snapshot.
	kubeDevicesSaveEvery = 30 * time.Second
	// kubeDevicesConfirmEvery is how often the time of the saved copy moves while nothing
	// changes, so that its age says since when it may be out of date.
	kubeDevicesConfirmEvery = 5 * time.Minute

	// kubeDevicesBlob is the last registry in local.db, and kubeDevicesConfirmedBlob the
	// time at which it was known to be complete.
	kubeDevicesBlob          = "devices.registry.v1"
	kubeDevicesConfirmedBlob = "devices.registry.v1.confirmed"

	// kubeDeviceAttempts is how often a command runs when another replica is faster
	// (devices.Runner).
	kubeDeviceAttempts = 5
)

// kubeDeviceCache is the part of the replica's zonecache that serves the devices.
type kubeDeviceCache interface {
	Snapshot() *zonecache.Snapshot
	OnPublish(func(*zonecache.Snapshot))
	SetInput(string, any)
}

type kubeDevicesOptions struct {
	Store  store.Store
	Scheme *runtime.Scheme
	Cache  kubeDeviceCache
	// Blobs keeps the registry for a start without the Kubernetes API; nil keeps none.
	Blobs      localdb.BlobStore
	Authorizer rbac.Authorizer
	// Recorder gets the events of dev-docs/device-agent.md 8.4, and one for each write.
	Recorder   audit.Recorder
	Membership cluster.Membership
	// Settings returns the settings in effect.
	Settings func() *config.Config
	// Pins are those of this node; without them it cannot make a config tag.
	Pins []string
	// Namespace holds the client group "default" of this installation.
	Namespace string
	Node      string
	// ExpectedClusterID, StartupTimeout and MaxAge decide about the saved registry as
	// about the zone snapshot.
	ExpectedClusterID       string
	StartupTimeout, MaxAge  time.Duration
	Resync, Collect, Saving time.Duration // zero: the defaults above
	Now                     func() time.Time
	Logger                  *slog.Logger
}

// kubeDevices is the deviceBackend for Kubernetes (dev-docs/device-agent.md 4.2). Every
// replica follows the Secrets of the devices and the enrollment tokens and serves them
// from memory. A command writes them directly, with the resourceVersion as the condition:
// there is no transaction, so the order of the writes is what makes a repeated request
// complete a broken one.
type kubeDevices struct {
	o       kubeDevicesOptions
	writes  store.Store   // Options.Store, with an audit event for each write
	changed chan struct{} // the registry or the settings: publish
	dirty   atomic.Bool   // the registry differs from the saved one
	turn    chan struct{} // one command at a time on this replica

	mu      sync.Mutex
	entries map[store.Key]kubeDeviceEntry
	gone    map[types.UID]time.Time // removed here or seen to be removed
	pass    uint64                  // number of the running resync
	version uint64                  // of the devices, counted up with each change
	live    bool                    // the store has delivered everything once
	saved   *kubeDevicesSaved       // served until then
	gaveUp  bool                    // no saved registry can be used
	image   *kubeDeviceImage        // nil after a change

	servedMu sync.Mutex
	served   uint64
	next     chan struct{} // closed when served rises
}

type kubeDeviceEntry struct {
	object store.Object
	pass   uint64
}

// kubeDeviceImage is one state of the registry. Its objects are shared.
type kubeDeviceImage struct {
	devices      []*devicev1.Device
	tokens       []*devicev1.DeviceToken
	byCredential map[string]*devicev1.Device
}

// kubeDevicesSaved is the document of kubeDevicesBlob: digests, never a secret.
type kubeDevicesSaved struct {
	ClusterID   string             `json:"clusterID"`
	ConfirmedAt time.Time          `json:"confirmedAt"`
	Devices     []*devicev1.Device `json:"devices"`
}

// kubeDevicesConfirmed is the document of kubeDevicesConfirmedBlob.
type kubeDevicesConfirmed struct {
	SHA256      string    `json:"sha256"` // of the registry it speaks of
	ConfirmedAt time.Time `json:"confirmedAt"`
}

var _ deviceBackend = (*kubeDevices)(nil)

func newKubeDevices(o kubeDevicesOptions) *kubeDevices {
	o.Resync = cmp.Or(o.Resync, kubeDevicesResync)
	o.Collect = cmp.Or(o.Collect, kubeDevicesCollect)
	o.Saving = cmp.Or(o.Saving, kubeDevicesSaveEvery)
	if o.Now == nil {
		o.Now = time.Now
	}
	o.Logger = o.Logger.With("component", "devices")
	k := &kubeDevices{o: o, changed: make(chan struct{}, 1), turn: make(chan struct{}, 1),
		entries: map[store.Key]kubeDeviceEntry{}, gone: map[types.UID]time.Time{}, next: make(chan struct{})}
	k.writes = audit.WrapStore(registryReads{o.Store, k}, o.Recorder, audit.WrapOptions{Node: o.Node, Scheme: o.Scheme, Logger: o.Logger, Now: o.Now})
	o.Cache.OnPublish(k.published)
	return k
}

// Serve follows the store and publishes the registry until ctx ends.
func (k *kubeDevices) Serve(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Go(func() { k.publishLoop(ctx) })
	wg.Go(func() { k.fallback(ctx) })
	wg.Go(func() { k.saveLoop(ctx) })
	defer wg.Wait()
	for ctx.Err() == nil {
		k.follow(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(kubeDevicesRetry):
		}
	}
	return nil
}

// follow reads both kinds in full and then each change, until the watch ends or the next
// resync is due. Opening a watch of an internal kind compares the informer with a
// complete list of the API first, which is the resync.
func (k *kubeDevices) follow(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, k.o.Resync)
	defer cancel()
	k.mu.Lock()
	k.pass++
	k.mu.Unlock()
	kinds := []store.Kind{devicev1.KindDevice, devicev1.KindDeviceToken}
	watches := make([]store.Watcher, len(kinds))
	for i, kind := range kinds {
		w, err := k.o.Store.Watch(ctx, kind, store.WatchOptions{})
		if err != nil {
			if ctx.Err() == nil {
				k.o.Logger.Warn("the managed devices cannot be followed; the last known ones stay in service", "kind", kind, "error", err)
			}
			return
		}
		defer w.Stop()
		watches[i] = w
	}
	complete := map[store.Kind]bool{}
	for {
		var ev store.Event
		var kind store.Kind
		var open bool
		select {
		case <-ctx.Done():
			return
		case ev, open = <-watches[0].ResultChan():
			kind = kinds[0]
		case ev, open = <-watches[1].ResultChan():
			kind = kinds[1]
		}
		switch {
		case !open:
			return
		case ev.Type == store.Bookmark:
			if !complete[kind] {
				complete[kind] = true
				version := ""
				if ev.Object != nil {
					version = ev.Object.GetResourceVersion()
				}
				k.sweep(kind, version, len(complete) == len(kinds))
			}
		case ev.Type == store.Deleted:
			k.remove(store.KeyOf(ev.Object), ev.Object.GetUID())
		default:
			k.fold(ev.Object)
		}
	}
}

// fold takes one object into the registry, unless a newer one is there.
func (k *kubeDevices) fold(o store.Object) {
	key := store.KeyOf(o)
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, gone := k.gone[o.GetUID()]; gone {
		return // the informer still showed what this replica has deleted
	}
	have, known := k.entries[key]
	if known && have.object.GetUID() == o.GetUID() && !newerResource(o.GetResourceVersion(), have.object.GetResourceVersion()) {
		have.pass = k.pass
		k.entries[key] = have
		return
	}
	k.entries[key] = kubeDeviceEntry{object: o, pass: k.pass}
	k.touch(key.Kind)
}

// remove takes an object out of the registry for good: an ID is never used twice.
func (k *kubeDevices) remove(key store.Key, uid types.UID) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.gone[uid] = k.o.Now()
	if have, known := k.entries[key]; known && have.object.GetUID() == uid {
		delete(k.entries, key)
		k.touch(key.Kind)
	}
}

// sweep ends the replay of a kind: what this pass has not seen exists no more, unless it
// is newer than the replay (version, empty from a store that names none).
func (k *kubeDevices) sweep(kind store.Kind, version string, complete bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for key, e := range k.entries {
		if key.Kind == kind && e.pass != k.pass && (version == "" || !newerResource(e.object.GetResourceVersion(), version)) {
			delete(k.entries, key)
			k.touch(kind)
		}
	}
	for uid, at := range k.gone {
		if k.o.Now().Sub(at) > 2*k.o.Resync {
			delete(k.gone, uid)
		}
	}
	if complete && !k.live {
		k.live, k.saved = true, nil
		k.touch(devicev1.KindDevice)
	}
}

// touch notes a change. The caller holds mu. A token changes nothing that queries need.
func (k *kubeDevices) touch(kind store.Kind) {
	k.image = nil
	if kind == devicev1.KindDevice {
		k.version++
		k.dirty.Store(true)
		k.wake()
	}
}

func (k *kubeDevices) wake() {
	select {
	case k.changed <- struct{}{}:
	default:
	}
}

// newerResource compares two resourceVersions of Secrets. They are numbers of one
// counter; anything else counts as newer, because it came later.
func newerResource(a, b string) bool {
	x, errA := strconv.ParseUint(a, 10, 64)
	y, errB := strconv.ParseUint(b, 10, 64)
	return errA != nil || errB != nil || x > y
}

// registry returns the present state and its version. ready is false while neither the
// store nor local.db has delivered one.
func (k *kubeDevices) registry() (image *kubeDeviceImage, version uint64, ready bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.image == nil {
		k.image = k.build()
	}
	return k.image, k.version, k.live || k.saved != nil
}

func (k *kubeDevices) build() *kubeDeviceImage {
	image := &kubeDeviceImage{byCredential: map[string]*devicev1.Device{}}
	if !k.live && k.saved != nil {
		image.devices = k.saved.Devices
	} else {
		for _, e := range k.entries {
			switch o := e.object.(type) {
			case *devicev1.Device:
				image.devices = append(image.devices, o)
			case *devicev1.DeviceToken:
				image.tokens = append(image.tokens, o)
			}
		}
	}
	slices.SortFunc(image.devices, func(a, b *devicev1.Device) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(image.tokens, func(a, b *devicev1.DeviceToken) int { return cmp.Compare(a.Name, b.Name) })
	for _, d := range image.devices {
		for _, c := range d.Spec.Credentials {
			image.byCredential[c.ID] = d
		}
	}
	return image
}

// publishLoop hands the registry to the policy index after each change.
func (k *kubeDevices) publishLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-k.changed:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(k.o.Collect):
		}
		select {
		case <-k.changed:
		default:
		}
		k.publish()
	}
}

func (k *kubeDevices) publish() {
	image, version, ready := k.registry()
	cfg := k.o.Settings()
	set := policy.DeviceSet{RecordAddress: cfg.Devices.RecordAddress, Devices: image.devices}
	instance, err := k.instance(cfg)
	if ready && err == nil && len(k.o.Pins) > 0 {
		// Without all of them the set is not complete: the answer to a device is then
		// "not available", never "unknown", and it does not throw its credential away.
		set.Enabled = cfg.Devices.Enabled
		set.Seed = deviceproto.Seed(deviceproto.SeedInput{Instance: instance, Endpoints: cfg.DeviceEndpoints(), Logging: cfg.DeviceLogging(), Pins: k.o.Pins})
	}
	k.o.Cache.SetInput(kubeDevicesInput, set)
	k.o.Cache.SetInput(kubeDevicesVersionInput, version) // last: whoever sees it, sees the set
}

// published is the hook of the zonecache.
func (k *kubeDevices) published(s *zonecache.Snapshot) {
	version, _ := s.Objects.Input(kubeDevicesVersionInput).(uint64)
	k.servedMu.Lock()
	defer k.servedMu.Unlock()
	if version > k.served {
		k.served = version
		close(k.next)
		k.next = make(chan struct{})
	}
}

// await returns when this node answers queries with everything up to version.
func (k *kubeDevices) await(ctx context.Context, version uint64) error {
	for {
		k.servedMu.Lock()
		served, next := k.served, k.next
		k.servedMu.Unlock()
		if served >= version {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-next:
		}
	}
}

// Apply implements deviceBackend: the settings are part of what the queries see.
func (k *kubeDevices) Apply(*config.Config) { k.wake() }

// Ready keeps a new pod out of the service until it knows the devices, or knows that it
// cannot get them in time. Only the first load counts: later the last registry stays.
func (k *kubeDevices) Ready() (bool, []string) {
	if !k.o.Settings().Devices.Enabled {
		return true, nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.live || k.saved != nil || k.gaveUp {
		return true, nil
	}
	return false, []string{"the managed devices are not loaded yet"}
}

// fallback serves the saved registry when the store does not answer in time
// (dev-docs/device-agent.md 4.2), and ends that when the copy is too old.
func (k *kubeDevices) fallback(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(k.o.StartupTimeout):
	}
	saved, err := k.load(ctx)
	if ctx.Err() != nil {
		return
	}
	k.mu.Lock()
	if k.live {
		k.mu.Unlock()
		return
	}
	if err != nil {
		k.gaveUp = true
		k.mu.Unlock()
		k.o.Logger.Warn("the Kubernetes API has not delivered the managed devices and there is no usable copy; their queries are refused until it does", "error", err)
		return
	}
	k.saved, k.image = saved, nil
	k.touch(devicev1.KindDevice)
	k.mu.Unlock()
	age := k.o.Now().Sub(saved.ConfirmedAt)
	k.o.Logger.Warn("the Kubernetes API has not delivered the managed devices; serving the last known ones", "devices", len(saved.Devices), "age", age.Round(time.Second), "maxAge", k.o.MaxAge)
	select {
	case <-ctx.Done():
		return
	case <-time.After(k.o.MaxAge - age):
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.live {
		k.saved, k.gaveUp = nil, true
		k.touch(devicev1.KindDevice)
		k.o.Logger.Error("the last known managed devices are older than store.kube.snapshot.maxAge; their queries are refused until the Kubernetes API answers")
	}
}

func (k *kubeDevices) load(ctx context.Context) (*kubeDevicesSaved, error) {
	if k.o.Blobs == nil {
		return nil, localdb.ErrNoBlob
	}
	blob, err := k.o.Blobs.GetBlob(ctx, kubeDevicesBlob)
	if err != nil {
		return nil, err
	}
	saved := &kubeDevicesSaved{}
	if err := json.Unmarshal(blob.Data, saved); err != nil {
		return nil, fmt.Errorf("the saved devices are damaged: %w", err)
	}
	if err := localdb.CheckClusterIdentity(k.o.ExpectedClusterID, k.o.Store.Info().ClusterID, saved.ClusterID); err != nil {
		return nil, err
	}
	var confirmed kubeDevicesConfirmed
	if later, err := k.o.Blobs.GetBlob(ctx, kubeDevicesConfirmedBlob); err == nil && json.Unmarshal(later.Data, &confirmed) == nil &&
		confirmed.SHA256 == digestOf(blob.Data) && confirmed.ConfirmedAt.After(saved.ConfirmedAt) {
		saved.ConfirmedAt = confirmed.ConfirmedAt
	}
	if age := k.o.Now().Sub(saved.ConfirmedAt); age > k.o.MaxAge {
		return nil, fmt.Errorf("the saved devices are %s old, store.kube.snapshot.maxAge is %s", age.Round(time.Second), k.o.MaxAge)
	}
	return saved, nil
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// saveLoop keeps the copy in local.db up to date.
func (k *kubeDevices) saveLoop(ctx context.Context) {
	if k.o.Blobs == nil {
		return
	}
	var digest string // of the copy that this process wrote
	var confirmed time.Time
	save := func(ctx context.Context) {
		at := k.confirmedAt()
		var err error
		switch {
		case k.dirty.Load():
			digest, err = k.save(ctx, at)
		case digest != "" && at.Sub(confirmed) >= kubeDevicesConfirmEvery:
			data, _ := json.Marshal(kubeDevicesConfirmed{SHA256: digest, ConfirmedAt: at})
			err = k.o.Blobs.PutBlob(ctx, kubeDevicesConfirmedBlob, data)
		default:
			return
		}
		if err == nil {
			confirmed = at
		} else if ctx.Err() == nil {
			k.o.Logger.Warn("the managed devices were not saved for a start without the Kubernetes API", "error", err)
		}
	}
	defer func() {
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), deviceStatusFlush)
		defer cancel()
		save(last)
	}()
	tick := time.NewTicker(k.o.Saving)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			save(ctx)
		}
	}
}

// save writes the registry of the store; nothing before it is complete or while the
// identity of the cluster is not known.
func (k *kubeDevices) save(ctx context.Context, at time.Time) (string, error) {
	k.mu.Lock()
	live := k.live
	k.mu.Unlock()
	id := k.o.Store.Info().ClusterID
	if !live || id == "" {
		return "", nil
	}
	k.dirty.Store(false)
	image, _, _ := k.registry()
	data, err := json.Marshal(kubeDevicesSaved{ClusterID: id, ConfirmedAt: at, Devices: image.devices})
	if err == nil {
		err = k.o.Blobs.PutBlob(ctx, kubeDevicesBlob, data)
	}
	if err != nil {
		k.dirty.Store(true)
		return "", err
	}
	return digestOf(data), nil
}

// confirmedAt is the last contact with the Kubernetes API, as for the zone snapshot.
func (k *kubeDevices) confirmedAt() time.Time {
	now := k.o.Now()
	if last := k.o.Store.Info().LastContact; !last.IsZero() && last.Before(now) {
		return last
	}
	return now
}

func kubeDevicesUnavailable(cause error) error {
	message := "the Kubernetes API does not answer"
	if cause == nil {
		message = "the managed devices are not loaded from the Kubernetes API yet"
	}
	return api.DeviceError(http.StatusServiceUnavailable, api.KeyUnavailable, message, "enrolled devices keep working; send the request again when the Kubernetes API is back", 5*time.Second)
}

// Settings implements deviceBackend. The built-in default group is default/default, but
// an installation in another namespace has its default group there.
func (k *kubeDevices) Settings(context.Context) (*config.Config, error) {
	cfg := k.o.Settings()
	if cfg.Devices.DefaultGroup != "" && cfg.Devices.DefaultGroup != "default/"+policy.DefaultGroupName || k.o.Namespace == "default" {
		return cfg, nil
	}
	if _, exists := k.o.Cache.Snapshot().Objects.Get(store.Key{Kind: "ClientGroup", Namespace: "default", Name: policy.DefaultGroupName}); exists {
		return cfg, nil
	}
	own := *cfg
	own.Devices.DefaultGroup = k.o.Namespace + "/" + policy.DefaultGroupName
	return &own, nil
}

// Instance implements deviceBackend.
func (k *kubeDevices) Instance(context.Context) (string, error) { return k.instance(k.o.Settings()) }

func (k *kubeDevices) instance(cfg *config.Config) (string, error) {
	if cfg.Devices.Instance != "" {
		return cfg.Devices.Instance, nil
	}
	if id := k.o.Store.Info().ClusterID; id != "" {
		return id, nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.saved != nil {
		return k.saved.ClusterID, nil // checked against the cluster ID of the host
	}
	return "", kubeDevicesUnavailable(nil)
}

// Forward implements deviceBackend: every replica writes itself.
func (k *kubeDevices) Forward(context.Context, devices.AgentCommand) (devices.AgentResult, bool, error) {
	return devices.AgentResult{}, false, nil
}

// Middleware implements deviceBackend: the registry needs nothing of a request.
func (k *kubeDevices) Middleware(next http.Handler) http.Handler { return next }

// Served implements deviceBackend.
func (k *kubeDevices) Served() []*devicev1.Device {
	image, _, _ := k.registry()
	return image.devices
}

// Peers implements deviceBackend.
func (k *kubeDevices) Peers(ctx context.Context) ([]cluster.Peer, error) {
	return otherNodes(ctx, k.o.Membership)
}

// DeviceIdentity is api.Options.DeviceIdentity.
func (k *kubeDevices) DeviceIdentity(_ *pipeline.Request, id string) (*pipeline.DeviceIdentity, bool) {
	index, _ := zonecache.View[*policy.Index](k.o.Cache.Snapshot(), policy.ViewName)
	return index.DeviceByID(id)
}

// DeviceByCredential implements devices.Reader.
func (k *kubeDevices) DeviceByCredential(_ context.Context, credentialID string) (*devicev1.Device, error) {
	image, _, ready := k.registry()
	if !ready {
		return nil, kubeDevicesUnavailable(nil)
	}
	if d := image.byCredential[credentialID]; d != nil {
		return d, nil
	}
	return nil, store.ErrNotFound
}

// Get implements devices.Reader.
func (k *kubeDevices) Get(_ context.Context, key store.Key, into store.Object) error {
	objects, err := k.objects()
	if err != nil {
		return err
	}
	return deviceObject(objects, key, into)
}

// List implements devices.Reader.
func (k *kubeDevices) List(_ context.Context, kind store.Kind, _ store.ListOptions) (store.ObjectList, error) {
	objects, err := k.objects()
	if err != nil {
		return store.ObjectList{}, err
	}
	return deviceObjectList(objects, kind)
}

func (k *kubeDevices) objects() (servingbuild.DeviceObjects, error) {
	image, _, ready := k.registry()
	if !ready {
		return servingbuild.DeviceObjects{}, kubeDevicesUnavailable(nil)
	}
	return servingbuild.DeviceObjects{Devices: image.devices, Tokens: image.tokens, Groups: k.o.Cache.Snapshot().Objects.ClientGroups()}, nil
}

// kubeDeviceTx implements devices.Tx without a transaction: each write takes effect at
// once. What a command decides by comes from the registry, which has the writes of this
// replica at once and those of the others a moment later; a write that was decided by
// something older is a conflict.
type kubeDeviceTx struct {
	k *kubeDevices
	// wrote is the version of the registry with the last write to a device.
	wrote uint64
	// failed is the object of the last failed write.
	failed store.Key
	// seats is the number of seats in use as this command knows it, and unseen, once it
	// was counted, how many more there are in the store.
	seats   int
	unseen  int
	counted bool
}

// Get implements devices.Tx.
func (t *kubeDeviceTx) Get(ctx context.Context, key store.Key, into store.Object) error {
	if key.Kind != devicev1.KindDevice && key.Kind != devicev1.KindDeviceToken && key.Kind != "ClientGroup" {
		return kubeDeviceRead(t.k.o.Store.Get(ctx, key, into))
	}
	return t.k.Get(ctx, key, into)
}

// List implements devices.Tx.
func (t *kubeDeviceTx) List(ctx context.Context, kind store.Kind, opts store.ListOptions) (store.ObjectList, error) {
	if kind != devicev1.KindDevice && kind != devicev1.KindDeviceToken && kind != "ClientGroup" {
		out, err := t.k.o.Store.List(ctx, kind, opts)
		return out, kubeDeviceRead(err)
	}
	out, err := t.k.List(ctx, kind, opts)
	if kind == devicev1.KindDevice {
		t.seats = countSeats(out.Items)
	}
	return out, err
}

// seat is 1 for a device in the registry that takes a seat.
func (k *kubeDevices) seat(key store.Key) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e, known := k.entries[key]; known {
		return countSeats([]store.Object{e.object})
	}
	return 0
}

func countSeats(list []store.Object) int {
	n := 0
	for _, o := range list {
		if d, ok := o.(*devicev1.Device); ok && d.Counts() {
			n++
		}
	}
	return n
}

// CountSeats implements seatCounter. counted comes from the registry, which can lack what
// another replica enrolled in this moment; near the limit of the license that would be
// one seat too many for each. This reads the Kubernetes API, and leaves only the time
// between this list and the write.
func (t *kubeDeviceTx) CountSeats(ctx context.Context, counted int) (int, error) {
	opts := store.ListOptions{Limit: 500}
	for seats := 0; !t.counted; {
		page, err := t.k.o.Store.List(ctx, devicev1.KindDevice, opts)
		if err != nil {
			return 0, kubeDeviceRead(err)
		}
		seats += countSeats(page.Items)
		for _, o := range page.Items {
			t.k.fold(o)
		}
		if opts.Continue = page.Continue; opts.Continue == "" {
			t.unseen, t.counted = seats-t.seats, true
		}
	}
	return counted + t.unseen, nil
}

// Apply implements devices.Tx.
func (t *kubeDeviceTx) Apply(ctx context.Context, o store.Object, opts store.ApplyOptions) (store.Object, error) {
	before := t.k.seat(store.KeyOf(o))
	out, err := t.k.writes.Apply(ctx, o, opts)
	if err != nil {
		t.failed = store.KeyOf(o)
		return nil, kubeDeviceWrite(err)
	}
	t.seats += countSeats([]store.Object{out}) - before
	t.k.fold(out)
	t.note(store.KeyOf(o).Kind)
	return out, nil
}

// Delete implements devices.Tx.
func (t *kubeDeviceTx) Delete(ctx context.Context, key store.Key, opts store.DeleteOptions) error {
	before := t.k.seat(key)
	err := t.k.writes.Delete(ctx, key, opts)
	if err != nil {
		t.failed = key
		return kubeDeviceWrite(err)
	}
	t.seats -= before
	t.k.remove(key, types.UID(opts.ExpectedUID))
	t.note(key.Kind)
	return nil
}

func (t *kubeDeviceTx) note(kind store.Kind) {
	if kind == devicev1.KindDevice {
		t.k.mu.Lock()
		t.wrote = t.k.version
		t.k.mu.Unlock()
	}
}

// RecordAudit implements devices.Tx. The write is done, so an event that cannot be
// recorded does not take it back.
func (t *kubeDeviceTx) RecordAudit(ctx context.Context, ev audit.Event) error {
	request, authz := store.AuditRequestFrom(ctx)
	ip := ev.Request.IP
	ev.Request = audit.Request{ID: request.ID, IP: cmp.Or(ip, request.IP), UA: request.UA, Method: request.Method, Path: request.Path}
	ev.Authz, ev.Node, ev.Manager = authz, t.k.o.Node, store.ManagerAPI
	if ev.Time.IsZero() {
		ev.Time = t.k.o.Now()
	}
	if ev.Actor.Kind == "" && ev.Actor.Name == "" && ev.Actor.ID == "" {
		if p, ok := auth.PrincipalFrom(ctx); ok {
			ev.Actor = audit.Actor{Kind: string(p.Kind), Name: p.Name, ID: p.ID}
		} else {
			ev.Actor.Name = store.ActorFrom(ctx)
		}
	}
	if err := t.k.o.Recorder.Record(context.WithoutCancel(ctx), audit.Sanitize(ev)); err != nil {
		t.k.o.Logger.WarnContext(ctx, "an audit event about managed devices was not recorded", "action", ev.Action, "error", err)
	}
	return nil
}

func kubeDeviceRead(err error) error {
	if kube.IsUnavailable(err) {
		return kubeDevicesUnavailable(err)
	}
	return err
}

// kubeDeviceWrite: a write whose answer is missing may have been stored.
func kubeDeviceWrite(err error) error {
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) || !kube.IsUnavailable(err) {
		return err
	}
	return deviceOutcomeUnknown()
}

// Run implements devices.Runner.
func (k *kubeDevices) Run(ctx context.Context, command devices.Command, fn func(context.Context, devices.Tx) error) error {
	k.mu.Lock()
	live := k.live
	k.mu.Unlock()
	if !live {
		return kubeDevicesUnavailable(nil) // a saved registry is for queries only
	}
	if err := k.authorize(ctx, command.Verbs); err != nil {
		return err
	}
	switch {
	case command.Background:
		ctx = store.WithActor(ctx, deviceJanitorActor)
	case len(command.Verbs) == 0:
		ctx = store.WithActor(ctx, deviceAgentActor)
	}
	wrote, err := k.attempts(ctx, fn)
	agent := len(command.Verbs) == 0 && !command.Background
	if agent && errors.Is(err, devices.ErrUnchanged) {
		_, wrote, _ = k.registry()
	} else if err != nil {
		return err
	}
	switch {
	case wrote == 0 || command.Background:
		return err
	case agent:
		// The next request of the machine is a query with the new credential.
		if k.await(ctx, wrote) != nil {
			return deviceOutcomeUnknown()
		}
		return err
	}
	wait, cancel := context.WithTimeout(ctx, deviceAdminWait)
	defer cancel()
	_ = k.await(wait, wrote) // it is stored: an answer before the queries see it is still right
	return nil
}

// attempts runs fn, again when another replica was faster, and returns the version of the
// registry with its last write to a device. The commands of one replica run one after
// another: machines that enroll at the same moment with one link would otherwise only
// keep each other from counting its uses.
func (k *kubeDevices) attempts(ctx context.Context, fn func(context.Context, devices.Tx) error) (wrote uint64, err error) {
	select {
	case k.turn <- struct{}{}:
		defer func() { <-k.turn }()
	case <-ctx.Done():
		return 0, deviceBusy()
	}
	for attempt := 1; ; attempt++ {
		tx := &kubeDeviceTx{k: k, wrote: wrote}
		err = fn(ctx, tx)
		wrote = tx.wrote
		if !errors.Is(err, store.ErrConflict) || attempt == kubeDeviceAttempts {
			return wrote, err
		}
		k.refresh(ctx, tx.failed)
		select {
		case <-ctx.Done():
			return wrote, ctx.Err()
		case <-time.After(time.Duration(attempt) * (10*time.Millisecond + rand.N(20*time.Millisecond))): //nolint:gosec // G404: spreads replicas, no secret
		}
	}
}

// refresh reads one object from the Kubernetes API: the watch may bring what the other
// replica wrote only later than the next attempt.
func (k *kubeDevices) refresh(ctx context.Context, key store.Key) {
	var o store.Object
	switch key.Kind {
	case devicev1.KindDevice:
		o = &devicev1.Device{}
	case devicev1.KindDeviceToken:
		o = &devicev1.DeviceToken{}
	default:
		return
	}
	switch err := k.o.Store.Get(ctx, key, o); {
	case err == nil:
		k.fold(o)
	case errors.Is(err, store.ErrNotFound):
		k.mu.Lock()
		have, known := k.entries[key]
		k.mu.Unlock()
		if known {
			k.remove(key, have.object.GetUID())
		}
	}
}

// authorize asks once more, right before the command, whether the principal may do it.
// The route has done so before; own, which counts at any scope, is left to the route.
func (k *kubeDevices) authorize(ctx context.Context, verbs []string) error {
	for _, verb := range verbs {
		if verb == "own" {
			continue
		}
		if _, err := auth.Authorize(ctx, k.o.Authorizer, rbac.Attributes{Resource: "devices", Verb: verb, Scope: rbac.Scope{Kind: rbac.ScopeCluster}}); err != nil {
			return &api.Error{Status: err.Status, Body: api.ErrorBody{Key: err.Key, Message: err.Message, Hint: err.Hint}}
		}
	}
	return nil
}

// registryReads answers the reads of the audit wrapper from the registry, so that the
// event of a write costs no request to the Kubernetes API.
type registryReads struct {
	store.Store
	k *kubeDevices
}

func (r registryReads) Get(ctx context.Context, key store.Key, into store.Object) error {
	if key.Kind == devicev1.KindDevice || key.Kind == devicev1.KindDeviceToken {
		return r.k.Get(ctx, key, into)
	}
	return r.Store.Get(ctx, key, into)
}
