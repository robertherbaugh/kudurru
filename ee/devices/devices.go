// Package devices enrolls and administers managed devices (dev-docs/device-agent.md 4
// to 8): the implementation of api.Devices, the agent API, native DNS profiles and the
// housekeeping.
//
// What an enrolled device needs to resolve names is not here but in internal/policy,
// internal/devicegate, internal/devicetls and internal/dnsserver, which know no
// license. The handlers for config, status, rotation and leaving are a stated
// exception to the rules of ee/README.md: they serve only machines that a licensed
// node enrolled, have no license gate, and no DNS answer depends on them.
//
// The package has no store of its own. cmd/kudurru gives it a Runner and a Reader for
// SQLite and for Kubernetes, and tests an implementation in memory.
package devices

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicestatus"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// Tx is what one command reads and writes. Every kind of object may be read; only
// Device and DeviceToken are written, both without a namespace and with the manager
// store.ManagerAPI. *sqlite.CommandTx fits all methods but RecordAudit.
//
// On SQLite it is one transaction: all of it is committed, or nothing. After an error
// from Apply or Delete the transaction is lost and fn has to return.
//
// On Kubernetes it is no transaction. Each Apply and Delete takes effect at once, in
// the order of the calls, so a command writes in an order in which a repeated request
// completes what a crash left: for an enrollment first the token (Uses and
// LastDevice), then the device (4.2). Two replicas can exceed a limit by one.
type Tx interface {
	// Get reads the object into into; store.ErrNotFound without one.
	Get(ctx context.Context, key store.Key, into store.Object) error
	// List returns all objects of a kind; a zero ListOptions is one complete page.
	List(ctx context.Context, kind store.Kind, opts store.ListOptions) (store.ObjectList, error)
	// Apply creates or replaces an object and returns it as stored, with UID and
	// resourceVersion. A replacement sets ApplyOptions.ExpectedResourceVersion to
	// what was read in this Tx, a creation sets CreateOnly. store.ErrConflict means
	// that somebody else was faster.
	Apply(ctx context.Context, obj store.Object, opts store.ApplyOptions) (store.Object, error)
	// Delete removes an object, with ExpectedUID and ExpectedResourceVersion set.
	Delete(ctx context.Context, key store.Key, opts store.DeleteOptions) error
	// RecordAudit writes one event of dev-docs/device-agent.md 8.4: on SQLite as part
	// of the transaction, on Kubernetes after the write. Action, Resource, Result and
	// Reason come from the command, Before and After from AuditDocument. An empty
	// Actor is the signed-in principal of the request; an agent's command sets it to
	// Kind "device-token" or "device" and the ID. Time, node and the request are
	// filled in here. The driver of SQLite adds its own events for each Apply and
	// Delete (device.create and so on), as for every other kind.
	RecordAudit(ctx context.Context, event audit.Event) error
}

// Command says on whose behalf Runner.Run works.
type Command struct {
	// Verbs are the permissions devices.<verb> that the signed-in principal needs. The
	// route has checked them; on SQLite they are checked again inside the
	// transaction, against the original credential of the request, so that a session
	// that ended or a role that was taken away meanwhile refuses the command. They are
	// needed at cluster scope, except own, which counts at any scope the principal
	// holds it at, as on the route: a zone-admin's binding is always scoped. Empty
	// for a command of an agent, whose credential or token fn checks itself with what
	// it reads in the Tx, and for Background.
	Verbs []string
	// Background is a command without a request (Janitor). It runs only on the
	// leader and waits for no publication.
	Background bool
}

// Runner runs commands on the store of this node.
type Runner interface {
	// Run calls fn once with a Tx, commits when fn returns nil, and returns only when
	// this node serves the change to its own queries, or the time of ctx is up. On
	// Kubernetes it calls fn again after store.ErrConflict, at most 5 times; so fn
	// starts from nothing each time and sets its results only at the end.
	//
	// For a command of an agent Run also waits when fn returned ErrUnchanged, until the
	// node serves what fn has read: a machine repeats a request whose answer was lost,
	// and its first query must not come before the publication of the first one.
	//
	// An error of fn comes back as it is. The errors of Run itself are *api.Error:
	// 401 and 403 of the second permission check, and 503 with the key unavailable,
	// generation_pending or completion_unknown; the last one means that the change may
	// have been committed. A static node answers 503 read_only and a follower 503
	// primary_required.
	Run(ctx context.Context, command Command, fn func(context.Context, Tx) error) error
}

// Reader reads what this node serves now, without a transaction. On SQLite that is
// the publication the request captured, also on a follower. Objects are shared and
// must not be modified.
type Reader interface {
	// DeviceByCredential returns the device that holds a credential with this ID, in
	// any state, or store.ErrNotFound. It is called for every request to the agent
	// API and must not read all devices (policy.Index.StoredDevice). The caller
	// compares the digest.
	DeviceByCredential(ctx context.Context, credentialID string) (*devicev1.Device, error)
	Get(ctx context.Context, key store.Key, into store.Object) error
	List(ctx context.Context, kind store.Kind, opts store.ListOptions) (store.ObjectList, error)
}

// License is the license of this node (10.3). *license.Manager gives the numbers; the
// implementation adds the number of nodes. Without a license every read, edit,
// revocation and re-enrollment still works.
type License interface {
	// Status returns the present state, for the texts of api.DeviceSeats.
	Status() license.Status
	// CheckNew returns nil when one more device may take a seat. counted is the number
	// of devices that count now (devicev1.Device.Counts), read in the same Tx and
	// without those that the command replaces; a batch that approves several calls it
	// for each with a number that is one higher. On SQLite the implementation also
	// binds the commit to the present license through tx. The error wraps
	// license.ErrDeviceLimit when no seat is free and license.ErrFeature when the
	// license covers no devices at all (license.Status.CheckDevices), or is that of
	// CheckNodes: a new device is refused as well while the cluster is over its node
	// limit. Its text names the numbers: it is for administrators, the audit trail and
	// the log, and never for an agent.
	CheckNew(ctx context.Context, tx Tx, counted int) error
	// CheckNodes returns an error wrapping license.ErrNodeLimit while the cluster has
	// more nodes than the license covers. The operations that the license middleware
	// lets pass call it themselves (api.Devices).
	CheckNodes(ctx context.Context) error
}

// NodeStatus is the status registry of one node.
type NodeStatus struct {
	Node    string
	Devices []devicestatus.Entry
	// Err is why the node did not answer; its devices are then missing from the merged
	// status and the answer is partial.
	Err error
}

// Options configures a Service. The fields up to Pins are required.
type Options struct {
	Runner  Runner
	Reader  Reader
	License License
	// Settings returns the settings that this node serves now, on SQLite those of the
	// publication that the request captured. The result is shared and read-only.
	Settings func(context.Context) (*config.Config, error)
	// Instance returns the identity of this server: devices.instance, or the cluster
	// ID of the store when that is empty. An error means that the store is not ready
	// and becomes 503 unavailable.
	Instance func(context.Context) (string, error)
	// Key is the encryption key, decoded. The check header (deviceproto.CheckKey) and
	// the removal codes (deviceproto.RemovalKey) come from it.
	Key []byte
	// Pins returns the pins of the config (devicetls.Certificates.Pins).
	Pins func() []string

	// Status gathers the registries of all nodes, this one first, within 2 seconds
	// per node; nil has none.
	Status func(context.Context) []NodeStatus
	// Forget removes a device from the registry of this node; nil does nothing.
	Forget func(id string)
	// Listener describes the devices listener of this node; nil means off.
	Listener func() api.DeviceListenerState
	// Interfaces returns the addresses of this node for the candidates of the setup;
	// nil reads those of the machine.
	Interfaces func() ([]netip.Addr, error)
	// Lookup resolves the host name of the browser for the candidates; nil uses the
	// resolver of the machine.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// Dial opens the connections of the setup check; nil uses a net.Dialer.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// DefaultNamespace holds the ClientGroup "default" that a device gets when its own
	// group does not exist, as policy.Options.DefaultNamespace; empty means "default".
	// Both have to name the same one, or the config tag of such a device differs from
	// the tag in its DNS answers.
	DefaultNamespace string
	// Roots are the certificate authorities of the setup check for webpki endpoints;
	// nil means those of the machine.
	Roots *x509.CertPool
	// Version is the release of this server without a leading v, for the file name of
	// the MSI command.
	Version string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Logger gets what an answer must not say, such as the numbers of a refused
	// enrollment; nil means slog.Default. Never a secret, a link or a code.
	Logger *slog.Logger
}

// Service implements api.Devices and runs the commands of the agents. It is safe for
// concurrent use.
type Service struct {
	opts       Options
	checkKey   []byte
	removalKey []byte
	tries      *limiter // of activation codes, by caller
	refused    *limiter // the audit events of refused enrollments, by source
}

// The default client group of every installation, which internal/policy uses for a
// device whose own group does not exist (TestTagMatchesTheIndex).
const (
	defaultNamespace = "default"
	defaultGroupName = "default"
)

// New returns the service, or an error that names a missing required option.
func New(opts Options) (*Service, error) {
	switch {
	case opts.Runner == nil:
		return nil, errors.New("devices: Options.Runner is required")
	case opts.Reader == nil:
		return nil, errors.New("devices: Options.Reader is required")
	case opts.License == nil:
		return nil, errors.New("devices: Options.License is required")
	case opts.Settings == nil:
		return nil, errors.New("devices: Options.Settings is required")
	case opts.Instance == nil:
		return nil, errors.New("devices: Options.Instance is required")
	case len(opts.Key) == 0:
		return nil, errors.New("devices: Options.Key is required")
	case opts.Pins == nil:
		return nil, errors.New("devices: Options.Pins is required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.DefaultNamespace == "" {
		opts.DefaultNamespace = defaultNamespace
	}
	if opts.Forget == nil {
		opts.Forget = func(string) {}
	}
	return &Service{
		opts:       opts,
		checkKey:   deviceproto.CheckKey(opts.Key),
		removalKey: deviceproto.RemovalKey(opts.Key),
		tries:      newLimiter(activationTries, time.Minute),
		refused:    newLimiter(1, time.Hour),
	}, nil
}
