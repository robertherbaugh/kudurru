package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/cluster"
	"github.com/robertherbaugh/kudurru/internal/cluster/internalapi"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicegate"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/store/localdb"
)

const (
	// deviceStatusTimeout bounds the answer of another node about the devices it saw
	// (dev-docs/device-agent.md 9.1).
	deviceStatusTimeout = 2 * time.Second
	// deviceStatusFlush bounds the last save at shutdown.
	deviceStatusFlush = 5 * time.Second
	// deviceRequestTimeout bounds a request to the agent API on the wire. It is longer
	// than what the handler gives a command, and longer than the limits of a DNS answer
	// that the devices listener is made for: a machine that enrolls through a follower
	// waits for the primary and for the pull.
	deviceRequestTimeout = 30 * time.Second
)

// deviceBackend is what the administration of devices and the agent API need of the store
// of this node (dev-docs/device-agent.md 4 and 8.5). servingDevices implements it for
// SQLite and kubeDevices for Kubernetes.
type deviceBackend interface {
	devices.Runner
	devices.Reader
	// Settings, Instance and Forward are the functions of the same names of
	// devices.Options and devices.HandlerOptions.
	Settings(ctx context.Context) (*config.Config, error)
	Instance(ctx context.Context) (string, error)
	Forward(ctx context.Context, command devices.AgentCommand) (devices.AgentResult, bool, error)
	// Apply takes the settings that came into effect.
	Apply(cfg *config.Config)
	// Middleware gives a request to the agent API what a command needs of it.
	Middleware(next http.Handler) http.Handler
	// Served returns the devices that this node serves now, outside of any request. They
	// are shared and must not be modified.
	Served() []*devicev1.Device
	// Peers returns the other nodes of the cluster with the address of their internal
	// listener.
	Peers(ctx context.Context) ([]cluster.Peer, error)
}

// deviceRuntime is everything about managed devices on this node that does not depend on
// the kind of store. It exists from the start, because the stages of the query path take
// the gate and the status registry, and gets its backend with mount.
type deviceRuntime struct {
	node    string
	host    *config.Config // as the node was started
	version string
	key     []byte
	prev    []byte
	pins    []string
	logger  *slog.Logger
	license *license.Manager
	client  *internalapi.Client
	blobs   localdb.BlobStore

	gate     *devicegate.Gate
	status   *devicestatus.Registry
	listener *deviceListener

	// settings are the cluster settings in effect; nil until the first apply. applied is
	// closed then.
	settings atomic.Pointer[config.Config]
	applied  chan struct{}
	once     sync.Once

	// The rest is set by mount, before anything runs.
	backend deviceBackend
	service *devices.Service
	agent   http.Handler
}

type deviceRuntimeOptions struct {
	// Config are the settings the node was started with.
	Config  *config.Config
	Version string
	// Key and PreviousKey are the encryption keys, nil without one.
	Key, PreviousKey []byte
	License          *license.Manager
	// Client reads the status of other nodes; nil without an internal listener.
	Client *internalapi.Client
	// Blobs keeps the status across restarts.
	Blobs      localdb.BlobStore
	Registerer prometheus.Registerer
	Logger     *slog.Logger
}

func newDeviceRuntime(o deviceRuntimeOptions) (*deviceRuntime, error) {
	d := &deviceRuntime{
		node: o.Config.Node.Name, host: o.Config, version: o.Version, key: o.Key, prev: o.PreviousKey,
		logger: o.Logger.With("component", "devices"), license: o.License, client: o.Client, blobs: o.Blobs,
		gate:    devicegate.New(devicegate.Options{QPS: o.Config.Devices.RateLimit.QPS, Burst: o.Config.Devices.RateLimit.Burst}),
		applied: make(chan struct{}),
	}
	if len(o.Key) > 0 {
		pins, err := devicetls.Pins(o.Key, o.PreviousKey)
		if err != nil {
			return nil, fmt.Errorf("devices: %w", err)
		}
		d.pins = pins
	}
	d.status = devicestatus.New(devicestatus.Options{
		RecordAddress: func() bool {
			cfg := d.settings.Load()
			return cfg != nil && cfg.Devices.RecordAddress
		},
		Public: func(endpoint string) bool {
			cfg := d.settings.Load()
			return cfg != nil && slices.ContainsFunc(cfg.DeviceEndpoints(), func(e deviceproto.Endpoint) bool {
				return e.ID == endpoint && e.Scope == deviceproto.ScopePublic
			})
		},
	})
	d.listener = newDeviceListener(d)
	if o.Registerer != nil {
		for _, c := range []prometheus.Collector{d.gate.Collector(), newDeviceCollector(d)} {
			if err := o.Registerer.Register(c); err != nil {
				return nil, fmt.Errorf("devices: %w", err)
			}
		}
	}
	return d, nil
}

// mount gives the runtime its store. nodes returns the number of nodes of the cluster for
// the node limit of the license.
func (d *deviceRuntime) mount(backend deviceBackend, namespace string, nodes func(context.Context) (int, error)) error {
	d.backend = backend
	if len(d.key) == 0 {
		// Without an encryption key there is neither a certificate, a removal code nor a
		// check of the endpoints: devices are not available on this node. devices.enabled
		// is refused with the listener's error and the API answers 501.
		d.logger.Info("managed devices are not available: there is no encryption key")
		return nil
	}
	service, err := devices.New(devices.Options{
		Runner: backend, Reader: backend, License: newDeviceLicense(d.license, nodes),
		Settings: backend.Settings, Instance: backend.Instance,
		Key: d.key, Pins: func() []string { return d.pins },
		Status: d.fleetStatus, Forget: d.status.Forget, Listener: d.listener.State,
		DefaultNamespace: namespace, Version: d.version, Logger: d.logger,
	})
	if err != nil {
		return err
	}
	handler, err := devices.NewHandler(devices.HandlerOptions{
		Service: service, Node: d.node, ClientAddr: deviceClientAddr, Forward: backend.Forward, ReadOnly: d.host.Cluster.Static(),
		Seen:   func(id string, from netip.Addr) { d.status.Touch(id, from, "", time.Now()) },
		Report: func(id string, report deviceproto.Status) { d.status.Report(id, report, time.Now()) },
	})
	if err != nil {
		return err
	}
	d.service = service
	// One instance for the devices listener and the API server, because its limits per
	// source are in memory.
	d.agent = withAgentDeadline(backend.Middleware(handler))
	return nil
}

// api returns the administration for api.Options, nil without an encryption key.
func (d *deviceRuntime) api() api.Devices {
	if d.service == nil {
		return nil
	}
	return d.service
}

// Observe implements pipeline.Observer: it notes when and from where a device was seen
// last. It runs for every query and changes nothing for one without a verified device.
func (d *deviceRuntime) Observe(req *pipeline.Request, _ *pipeline.Response, _ error, _ time.Duration) {
	if dev := req.Client.Device; dev.Verified() {
		d.status.Touch(dev.Identity.ID, req.Client.Addr.Addr(), req.Client.Proto.String(), time.Now())
	}
}

// apply makes the cluster settings effective: the listener follows devices.enabled, and
// the gate and the registry their limits. It is called with each settings change, the
// first time when the settings of the store are known.
func (d *deviceRuntime) apply(cfg *config.Config) {
	d.settings.Store(cfg)
	d.gate.SetLimits(cfg.Devices.RateLimit.QPS, cfg.Devices.RateLimit.Burst)
	if d.backend != nil {
		d.backend.Apply(cfg)
	}
	d.once.Do(func() { close(d.applied) })
	d.listener.changed()
}

// inUse is api.Options.DevicesInUse.
func (d *deviceRuntime) inUse() int {
	n := 0
	for _, dev := range d.served() {
		if dev.Counts() {
			n++
		}
	}
	return n
}

func (d *deviceRuntime) served() []*devicev1.Device {
	if d.backend == nil {
		return nil
	}
	return d.backend.Served()
}

// messages is api.Options.DeviceMessages. The state of the listener matters also on a node
// that cannot administer devices.
func (d *deviceRuntime) messages(ctx context.Context) []api.DiagnosisMessage {
	if d.service == nil {
		if m, ok := devices.ListenerMessage(d.listener.State()); ok {
			return []api.DiagnosisMessage{m}
		}
		return nil
	}
	return d.service.Diagnose(ctx)
}

// internalStatus is internalapi.ServerOptions.Devices.
func (d *deviceRuntime) internalStatus(context.Context) (*internalapi.DeviceStatusList, error) {
	return &internalapi.DeviceStatusList{Node: d.node, Devices: d.status.Snapshot()}, nil
}

// fleetStatus is devices.Options.Status: the registries of all nodes, this one first.
func (d *deviceRuntime) fleetStatus(ctx context.Context) []devices.NodeStatus {
	out := []devices.NodeStatus{{Node: d.node, Devices: d.status.Snapshot()}}
	bound, cancel := context.WithTimeout(ctx, deviceStatusTimeout)
	defer cancel()
	peers, err := d.backend.Peers(bound)
	if err != nil {
		d.logger.WarnContext(ctx, "the nodes of the cluster are not known", "error", err)
		return append(out, devices.NodeStatus{Node: "cluster", Err: errors.New("the list of nodes could not be read")})
	}
	answers := make([]devices.NodeStatus, len(peers))
	var wg sync.WaitGroup
	for i, peer := range peers {
		wg.Go(func() { answers[i] = d.peerStatus(bound, peer) })
	}
	wg.Wait()
	return append(out, answers...)
}

// peerStatus asks one node. The error is for the administrator who reads the list; the
// cause goes into the log.
func (d *deviceRuntime) peerStatus(ctx context.Context, peer cluster.Peer) devices.NodeStatus {
	out := devices.NodeStatus{Node: peer.Name}
	if d.client == nil || peer.Address == "" {
		out.Err = errors.New("the internal address of this node is not known")
		return out
	}
	list, err := d.client.Devices(ctx, peer.Address)
	switch {
	case err == nil:
		out.Devices = list.Devices
		return out
	case errors.Is(err, internalapi.ErrDevicesUnsupported):
		out.Err = errors.New("this node runs a release without managed devices")
	case errors.Is(err, context.DeadlineExceeded):
		out.Err = fmt.Errorf("no answer within %s", deviceStatusTimeout)
	default:
		out.Err = errors.New("the internal listener of this node did not answer")
	}
	d.logger.DebugContext(ctx, "no device status from a node", "node", peer.Name, "address", peer.Address, "error", err)
	return out
}

// runStatus keeps the status registry across restarts: it loads the saved entries, saves
// them every devicestatus.SaveEvery and at the end, and forgets removed devices.
func (d *deviceRuntime) runStatus(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return nil
	case <-d.applied: // devices.recordAddress decides whether the saved addresses stay
	}
	if err := d.status.Load(ctx, d.blobs); err != nil && ctx.Err() == nil {
		d.logger.Warn("the saved status of the devices was not loaded", "error", err)
	}
	save := func(ctx context.Context) {
		if err := d.status.Save(ctx, d.blobs); err != nil && ctx.Err() == nil {
			d.logger.Warn("the status of the devices was not saved", "error", err)
		}
	}
	defer func() {
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), deviceStatusFlush)
		defer cancel()
		save(last)
	}()
	tick := time.NewTicker(devicestatus.SaveEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			d.prune()
			save(ctx)
		}
	}
}

// prune forgets the devices that are gone for a day.
func (d *deviceRuntime) prune() {
	served := d.served()
	known := make(map[string]bool, len(served))
	for _, dev := range served {
		known[dev.Name] = true
	}
	d.status.Prune(func(id string) bool { return known[id] }, time.Now())
}

// deviceJanitorRetry is the pause after a run of the janitor that failed.
const deviceJanitorRetry = 15 * time.Second

// runJanitor removes what is already without effect. It runs on the leader only. The first
// run may come before the node serves anything, so only a second failure is reported.
func (d *deviceRuntime) runJanitor(ctx context.Context) error {
	for failed := 0; ; {
		pause := devices.JanitorEvery
		if err := d.service.Janitor(ctx); err != nil {
			pause = min(pause, deviceJanitorRetry)
			if failed++; failed == 2 && ctx.Err() == nil {
				d.logger.Warn("expired enrollment tokens and credentials were not removed", "error", err)
			}
		} else {
			failed = 0
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
	}
}

// runnables adds what runs beside the listeners.
func (d *deviceRuntime) runnables(add func(name string, leaderOnly bool, fn func(context.Context) error) error) error {
	if err := add("devices-listener", false, d.listener.run); err != nil {
		return err
	}
	if err := add("devices-status", false, d.runStatus); err != nil {
		return err
	}
	if d.service == nil || d.host.Cluster.Static() {
		return nil // file-managed devices have no token, no code and no rotation
	}
	return add("devices-janitor", true, d.runJanitor)
}

// deviceClientAddr returns the address of a machine: behind the trusted proxies of the API
// server the one of the client, on the devices listener the one of the connection, whatever
// a header says (dev-docs/device-agent.md 5.9).
func deviceClientAddr(r *http.Request) netip.Addr {
	if a := api.ClientIP(r.Context()); a.IsValid() {
		return a.Unmap()
	}
	a, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return a.Addr().Unmap()
}

// withAgentDeadline gives a request to the agent API its own time on the connection. The
// limits of the devices listener are those of a DNS query and would end the answer to an
// enrollment before it is there; the API server has none at all.
func withAgentDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, end := http.NewResponseController(w), time.Now().Add(deviceRequestTimeout)
		_ = conn.SetReadDeadline(end)
		_ = conn.SetWriteDeadline(end)
		next.ServeHTTP(w, r)
	})
}

// deviceCollector exports how many devices there are and whether their listener is up. No
// metric has a label for a device.
type deviceCollector struct {
	runtime     *deviceRuntime
	devices, up *prometheus.Desc
}

func newDeviceCollector(d *deviceRuntime) *deviceCollector {
	return &deviceCollector{
		runtime: d,
		devices: prometheus.NewDesc("kudurru_devices", "Managed devices by state. Active and disabled ones count against the license.", []string{"state"}, nil),
		up:      prometheus.NewDesc("kudurru_devices_listener_up", "1 while the devices listener of this node serves, 0 while it is off or could not start.", nil, nil),
	}
}

func (c *deviceCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.devices
	ch <- c.up
}

func (c *deviceCollector) Collect(ch chan<- prometheus.Metric) {
	states := map[devicev1.DeviceState]int{devicev1.StateActive: 0, devicev1.StateDisabled: 0, devicev1.StatePending: 0}
	for _, d := range c.runtime.served() {
		if _, known := states[d.Spec.State]; known {
			states[d.Spec.State]++
		}
	}
	for state, n := range states {
		ch <- prometheus.MustNewConstMetric(c.devices, prometheus.GaugeValue, float64(n), string(state))
	}
	up := 0.0
	if c.runtime.listener.State().State == api.DeviceListenerListening {
		up = 1
	}
	ch <- prometheus.MustNewConstMetric(c.up, prometheus.GaugeValue, up)
}

// deviceLicense implements devices.License with the license manager of this node and the
// number of its cluster's nodes.
type deviceLicense struct {
	manager *license.Manager
	nodes   func(context.Context) (int, error)

	mu    sync.Mutex
	count int
	until time.Time
}

// deviceNodeCountTTL is how long the number of nodes is reused, as in the license check of
// the API.
const deviceNodeCountTTL = 10 * time.Second

func newDeviceLicense(m *license.Manager, nodes func(context.Context) (int, error)) *deviceLicense {
	return &deviceLicense{manager: m, nodes: nodes}
}

// Status implements devices.License. It takes no lock of the manager, because a command
// holds that lock until it has committed.
func (l *deviceLicense) Status() license.Status { return l.manager.Capture().Status() }

// CheckNodes implements devices.License.
func (l *deviceLicense) CheckNodes(ctx context.Context) error { return l.checkNodes(ctx, l.Status()) }

func (l *deviceLicense) checkNodes(ctx context.Context, s license.Status) error {
	if n := l.nodeCount(ctx); n > s.Nodes {
		return fmt.Errorf("%w: the cluster has %d nodes and the license (state %s) allows %d", license.ErrNodeLimit, n, s.State, s.Nodes)
	}
	return nil
}

// nodeCount returns the number of nodes, 0 while it is not known: like the API, this never
// refuses anybody because of a failure of its own.
func (l *deviceLicense) nodeCount(ctx context.Context) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); now.After(l.until) {
		if n, err := l.nodes(ctx); err == nil {
			l.count, l.until = n, now.Add(deviceNodeCountTTL)
		}
	}
	return l.count
}

// commitChecker is a Tx that can bind its commit to a condition: the one of SQLite.
type commitChecker interface {
	RequireCommitCheck(check func(context.Context) error) error
}

// seatCounter is a Tx whose List can lack a device that another node has just enrolled:
// the one of Kubernetes. CountSeats returns counted as it is in the store now.
type seatCounter interface {
	CountSeats(ctx context.Context, counted int) (int, error)
}

// seatMargin is how close to the limit the seats are counted in the store: more than the
// replicas of a cluster can enroll before they see each other's devices.
const seatMargin = 50

// errLicenseChanged takes back a command whose license ended or was replaced meanwhile.
var errLicenseChanged = &api.Error{Status: http.StatusServiceUnavailable, Body: api.ErrorBody{
	Key: api.KeyUnavailable, Message: "the license changed while the request ran; nothing was changed", Hint: "send the request again"}}

// CheckNew implements devices.License.
func (l *deviceLicense) CheckNew(ctx context.Context, tx devices.Tx, counted int) error {
	cut := l.manager.Capture()
	status := cut.Status()
	if err := l.checkNodes(ctx, status); err != nil {
		return err
	}
	if tx, ok := tx.(seatCounter); ok && errors.Is(status.CheckDevices(counted+seatMargin), license.ErrDeviceLimit) {
		var err error
		if counted, err = tx.CountSeats(ctx, counted); err != nil {
			return err
		}
	}
	if err := status.CheckDevices(counted); err != nil {
		return err
	}
	if tx, ok := tx.(commitChecker); ok {
		return tx.RequireCommitCheck(func(context.Context) error {
			if !cut.Current() {
				return errLicenseChanged
			}
			return nil
		})
	}
	return nil
}

var (
	_ pipeline.Observer    = (*deviceRuntime)(nil)
	_ prometheus.Collector = (*deviceCollector)(nil)
	_ devices.License      = (*deviceLicense)(nil)
)
