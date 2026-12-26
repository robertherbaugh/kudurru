package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/providercoordinator"
	"github.com/robertherbaugh/kudurru/internal/cluster"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/rbac"
	"github.com/robertherbaugh/kudurru/internal/serving"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	"github.com/robertherbaugh/kudurru/internal/servingbuild"
	"github.com/robertherbaugh/kudurru/internal/servingdns"
	"github.com/robertherbaugh/kudurru/internal/servinghttp"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

const (
	// deviceAdminWait bounds how long an administrator waits until this node serves his
	// change. The change is committed; the answer then says so.
	deviceAdminWait = 10 * time.Second
	// deviceAgentActor names the agent API in the events that the store writes for each
	// object. The events of dev-docs/device-agent.md 8.4 name the token or the device.
	deviceAgentActor = "system:devices-agent-api"
	// deviceJanitorActor is the same for the housekeeping.
	deviceJanitorActor = "system:devices-janitor"

	// keyCompletionUnknown is the error of a change that may have been committed.
	keyCompletionUnknown = "completion_unknown"
)

// servingDevices runs the administration of devices and the agent API on the complete
// SQLite runtime (dev-docs/device-agent.md 4.1 and 8.5). Reads come from the publication
// that the request captured, or from the one this node serves now; every change is one
// command of the elected writer.
type servingDevices struct {
	s      *servingRuntime
	logger *slog.Logger
	// static are the nodes of a cluster with file-managed objects; nil elsewhere.
	static cluster.Membership
	// capture gives a request to the agent API the publication that this node serves.
	capture func(http.Handler) http.Handler
	group   deviceCommitGroup
	// service runs a command that a follower sends. serve.go sets it before anything runs.
	service *devices.Service
}

var _ deviceBackend = (*servingDevices)(nil)

func newServingDevices(s *servingRuntime, static cluster.Membership, capture func(http.Handler) http.Handler, logger *slog.Logger) *servingDevices {
	d := &servingDevices{s: s, static: static, capture: capture, logger: logger.With("component", "devices")}
	d.group.commit = d.commitAgents
	d.group.served = d.serves
	d.group.changed = s.publisher.Subscribe
	d.group.window = deviceGroupWindow
	return d
}

// deviceSettings are the settings and the identity that a command read in its own
// transaction, for what the service asks for while the command runs.
type deviceSettings struct {
	config    *config.Config
	clusterID string
}

type deviceSettingsKey struct{}

// view returns what this node serves: for a request the publication that it captured, and
// else the present one. The values are immutable and stay valid after the lease.
func (d *servingDevices) view(ctx context.Context) (servingbuild.DeviceObjects, *policy.Index, error) {
	lease, err := servinghttp.CloneLease(ctx)
	if errors.Is(err, serving.ErrReleased) {
		lease, err = d.s.publisher.Capture()
	}
	if err != nil {
		return servingbuild.DeviceObjects{}, nil, currentCommandAPIError(err)
	}
	defer lease.Release()
	runtime, _ := lease.Bundle().Component("runtime")
	owner, _ := runtime.(*servingbuild.RuntimeOwner)
	value, _ := lease.Bundle().Component("policy")
	index, _ := value.(*policy.Index)
	objects := owner.DeviceObjects()
	if objects.Config == nil || index == nil {
		return servingbuild.DeviceObjects{}, nil, currentCommandAPIError(serving.ErrPending)
	}
	return objects, index, nil
}

// Settings implements deviceBackend.
func (d *servingDevices) Settings(ctx context.Context) (*config.Config, error) {
	if own, ok := ctx.Value(deviceSettingsKey{}).(deviceSettings); ok {
		return own.config, nil
	}
	objects, _, err := d.view(ctx)
	return objects.Config, err
}

// Instance implements deviceBackend.
func (d *servingDevices) Instance(ctx context.Context) (string, error) {
	own, ok := ctx.Value(deviceSettingsKey{}).(deviceSettings)
	if !ok {
		objects, _, err := d.view(ctx)
		if err != nil {
			return "", err
		}
		own = deviceSettings{config: objects.Config, clusterID: objects.ClusterID}
	}
	if own.config.Devices.Instance != "" {
		return own.config.Devices.Instance, nil
	}
	return own.clusterID, nil
}

// DeviceByCredential implements devices.Reader.
func (d *servingDevices) DeviceByCredential(ctx context.Context, credentialID string) (*devicev1.Device, error) {
	_, index, err := d.view(ctx)
	if err != nil {
		return nil, err
	}
	if device, ok := index.StoredDevice(credentialID); ok {
		return device, nil
	}
	return nil, store.ErrNotFound
}

// Get implements devices.Reader.
func (d *servingDevices) Get(ctx context.Context, key store.Key, into store.Object) error {
	objects, _, err := d.view(ctx)
	if err != nil {
		return err
	}
	return deviceObject(objects, key, into)
}

// List implements devices.Reader.
func (d *servingDevices) List(ctx context.Context, kind store.Kind, _ store.ListOptions) (store.ObjectList, error) {
	objects, _, err := d.view(ctx)
	if err != nil {
		return store.ObjectList{}, err
	}
	return deviceObjectList(objects, kind)
}

// Served implements deviceBackend.
func (d *servingDevices) Served() []*devicev1.Device {
	objects, _, err := d.view(context.Background())
	if err != nil {
		return nil
	}
	return objects.Devices
}

// deviceObject copies one of the objects that this node serves into into.
func deviceObject(objects servingbuild.DeviceObjects, key store.Key, into store.Object) error {
	switch into := into.(type) {
	case *devicev1.Device:
		if i := slices.IndexFunc(objects.Devices, func(o *devicev1.Device) bool { return o.Name == key.Name }); i >= 0 {
			*into = *objects.Devices[i]
			return nil
		}
	case *devicev1.DeviceToken:
		if i := slices.IndexFunc(objects.Tokens, func(o *devicev1.DeviceToken) bool { return o.Name == key.Name }); i >= 0 {
			*into = *objects.Tokens[i]
			return nil
		}
	case *public.ClientGroup:
		if i := slices.IndexFunc(objects.Groups, func(o *public.ClientGroup) bool { return o.Name == key.Name && o.Namespace == key.Namespace }); i >= 0 {
			*into = *objects.Groups[i]
			return nil
		}
	default:
		return fmt.Errorf("devices: %s is not served to the devices administration", key.Kind)
	}
	return store.ErrNotFound
}

// deviceObjectList returns all objects of a kind that this node serves. They are shared.
func deviceObjectList(objects servingbuild.DeviceObjects, kind store.Kind) (store.ObjectList, error) {
	var out store.ObjectList
	switch kind {
	case devicev1.KindDevice:
		out.Items = asObjects(objects.Devices)
	case devicev1.KindDeviceToken:
		out.Items = asObjects(objects.Tokens)
	case "ClientGroup":
		out.Items = asObjects(objects.Groups)
	default:
		return out, fmt.Errorf("devices: %s is not served to the devices administration", kind)
	}
	return out, nil
}

func asObjects[T store.Object](in []T) []store.Object {
	out := make([]store.Object, len(in))
	for i, o := range in {
		out[i] = o
	}
	return out
}

// Peers implements deviceBackend. The nodes of an enrolled cluster are in the replicated
// member list, which every member has.
func (d *servingDevices) Peers(ctx context.Context) ([]cluster.Peer, error) {
	if d.static != nil {
		return otherNodes(ctx, d.static)
	}
	own, owner, err := d.s.opts.Store.ReadMemberEnrollment(ctx)
	if errors.Is(err, sqlite.ErrMemberEnrollmentPending) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []cluster.Peer
	if owner.State() == nil {
		return nil, nil
	}
	for _, m := range owner.State().Members() {
		if !m.Revoked && m.ID != own.MemberID {
			out = append(out, cluster.Peer{Name: m.Name, Address: m.Address})
		}
	}
	return out, nil
}

func otherNodes(ctx context.Context, membership cluster.Membership) ([]cluster.Peer, error) {
	peers, err := membership.Peers(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(peers), func(p cluster.Peer) bool { return p.Self }), nil
}

// Apply implements deviceBackend. The settings that queries see are in the publication.
func (d *servingDevices) Apply(*config.Config) {}

// Middleware implements deviceBackend.
func (d *servingDevices) Middleware(next http.Handler) http.Handler { return d.capture(next) }

// DeviceIdentity is api.Options.DeviceIdentity: the device of a query that an administrator
// asks as this device, from the publication that the query uses.
func (d *servingDevices) DeviceIdentity(req *pipeline.Request, id string) (*pipeline.DeviceIdentity, bool) {
	index, err := servingdns.Component[*policy.Index](req, "policy")
	if err != nil {
		return nil, false
	}
	return index.DeviceByID(id)
}

// deviceTx is one transaction of the elected writer as devices.Tx. It can carry the
// commands of several machines: each reads all devices and all tokens, so they are read once
// and kept in step with what the commands write.
type deviceTx struct {
	*sqlite.CommandTx
	lists  map[store.Kind][]store.Object // by name; the objects are shared and never modified
	checks []func(context.Context) error
	wrote  bool // the present command has staged something, or tried to
}

func newDeviceTx(tx *sqlite.CommandTx) *deviceTx {
	return &deviceTx{CommandTx: tx, lists: map[store.Kind][]store.Object{}}
}

// List implements devices.Tx.
func (t *deviceTx) List(ctx context.Context, kind store.Kind, opts store.ListOptions) (store.ObjectList, error) {
	if kind != devicev1.KindDevice && kind != devicev1.KindDeviceToken || !reflect.ValueOf(opts).IsZero() {
		return t.CommandTx.List(ctx, kind, opts)
	}
	if t.lists[kind] == nil {
		list, err := t.CommandTx.List(ctx, kind, opts)
		if err != nil {
			return store.ObjectList{}, err
		}
		items := append(make([]store.Object, 0, len(list.Items)), list.Items...) // not nil when empty
		slices.SortFunc(items, func(a, b store.Object) int { return strings.Compare(a.GetName(), b.GetName()) })
		t.lists[kind] = items
	}
	return store.ObjectList{Items: slices.Clone(t.lists[kind])}, nil
}

// Apply implements devices.Tx.
func (t *deviceTx) Apply(ctx context.Context, obj store.Object, opts store.ApplyOptions) (store.Object, error) {
	t.wrote = true
	stored, err := t.CommandTx.Apply(ctx, obj, opts)
	if err == nil {
		t.keep(store.KeyOf(stored), stored)
	}
	return stored, err
}

// Delete implements devices.Tx.
func (t *deviceTx) Delete(ctx context.Context, key store.Key, opts store.DeleteOptions) error {
	t.wrote = true
	err := t.CommandTx.Delete(ctx, key, opts)
	if err == nil {
		t.keep(key, nil)
	}
	return err
}

// keep puts the new state of an object into the list of its kind; nil removes it.
func (t *deviceTx) keep(key store.Key, stored store.Object) {
	list := t.lists[key.Kind]
	if list == nil {
		return
	}
	i, found := slices.BinarySearchFunc(list, key.Name, func(o store.Object, name string) int { return strings.Compare(o.GetName(), name) })
	switch {
	case found && stored == nil:
		list = slices.Delete(list, i, i+1)
	case found:
		list[i] = stored
	case stored != nil:
		list = slices.Insert(list, i, stored)
	}
	t.lists[key.Kind] = list
}

// RequireCommitCheck binds the commit to one more condition, such as the license. The
// transaction takes a few of its own only, so all of them are one for it.
func (t *deviceTx) RequireCommitCheck(check func(context.Context) error) error {
	if check == nil {
		return replication.ErrInvalid
	}
	t.checks = append(t.checks, check)
	if len(t.checks) > 1 {
		return nil
	}
	return t.CommandTx.RequireCommitCheck(func(ctx context.Context) error {
		for _, check := range t.checks {
			if err := check(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

// RecordAudit implements devices.Tx. The driver fills in the request, the time and, for an
// event without an actor, the principal of the context.
func (t *deviceTx) RecordAudit(ctx context.Context, ev audit.Event) error {
	t.wrote = true
	entry := sqlite.AuditEntry{
		Time: ev.Time, Action: ev.Action, Key: store.Key{Kind: store.Kind(ev.Resource.Kind), Namespace: ev.Resource.Namespace, Name: ev.Resource.Name},
		Manager: store.ManagerAPI, Result: ev.Result, Reason: ev.Reason, Before: ev.Before, After: ev.After, ClientIP: ev.Request.IP,
	}
	if ev.Actor.Kind != "" || ev.Actor.Name != "" || ev.Actor.ID != "" {
		entry.Actor = ev.Actor.String()
	}
	return t.CommandTx.RecordAudit(ctx, entry)
}

// Run implements devices.Runner.
func (d *servingDevices) Run(ctx context.Context, command devices.Command, fn func(context.Context, devices.Tx) error) error {
	if d.s.opts.Config.Cluster.Static() {
		return deviceReadOnly()
	}
	switch {
	case command.Background:
		return d.runBackground(ctx, fn)
	case len(command.Verbs) == 0:
		return d.runAgent(ctx, fn)
	}
	return d.runAdmin(ctx, command.Verbs, fn)
}

func deviceReadOnly() error {
	return &api.Error{Status: http.StatusServiceUnavailable, Body: api.ErrorBody{Key: api.KeyReadOnly, Message: "devices are managed in the object files of this node",
		Hint: "kudurru devices provision --offline makes a Device document for objects.d"}}
}

// deviceCommand is one attempt at a command: how far it came, its own error, kept apart
// from that of the transaction, and what it committed.
type deviceCommand struct {
	fn     func(context.Context, devices.Tx) error
	chain  *providercoordinator.Chain
	failed error // of fn
	staged bool  // fn succeeded: from here on only the commit was missing

	// The rest belongs to a command of a machine, which shares its transaction with
	// others (commitAgents). done is closed when the transaction has ended.
	request context.Context //nolint:containedctx // the values of the request, while another one runs its command
	done    chan struct{}
	err     error                 // of the transaction
	target  replication.Authority // what it installed
	changed bool
}

// command returns the context for one attempt at a command. The chain is how the
// coordinator tells what the command installed.
func (d *servingDevices) command(ctx context.Context, fn func(context.Context, devices.Tx) error) (context.Context, *deviceCommand) {
	c := &deviceCommand{fn: fn, chain: d.s.providers.NewChain()}
	return providercoordinator.WithChain(ctx, c.chain), c
}

// body runs fn with the settings as they are in the transaction, so that a command never
// decides by settings that another one has replaced.
func (c *deviceCommand) body(ctx context.Context, s *servingRuntime, tx *sqlite.CommandTx) error {
	cfg, err := s.commandSettings(ctx, tx)
	if err != nil {
		return err
	}
	return c.run(ctx, cfg, newDeviceTx(tx))
}

func (c *deviceCommand) run(ctx context.Context, cfg *config.Config, tx *deviceTx) error {
	ctx = context.WithValue(ctx, deviceSettingsKey{}, deviceSettings{config: cfg, clusterID: tx.Authority().ClusterID})
	tx.wrote = false
	c.failed = c.fn(ctx, tx)
	c.staged = c.failed == nil
	return c.failed
}

// result returns the error of Run for the error of the transaction.
func (c *deviceCommand) result(ctx context.Context, logger *slog.Logger, err error) error {
	if err == nil {
		return nil
	}
	if c.failed != nil {
		return currentCommandAPIError(c.failed)
	}
	err = currentCommandAPIError(err)
	if known := (*api.Error)(nil); errors.As(err, &known) || !c.staged {
		return err // a check before the commit refused it
	}
	// The commit itself failed or was interrupted. Nobody can tell from here whether it
	// is stored, and the same request may be sent again in both cases.
	logger.WarnContext(ctx, "it is not known whether a change of the devices was stored", "error", err)
	return deviceOutcomeUnknown()
}

func deviceOutcomeUnknown() error {
	return &api.Error{Status: http.StatusServiceUnavailable, Body: api.ErrorBody{Key: keyCompletionUnknown,
		Message: "the change may have been stored, but this node does not serve it yet", Hint: "load the devices again before you repeat the change"}}
}

// runAdmin runs a command of a signed-in principal. It is captured again when another
// commit was faster, because it carries nothing from its first capture into the
// transaction: the devices are read there, and an edit names the version it saw.
func (d *servingDevices) runAdmin(ctx context.Context, verbs []string, fn func(context.Context, devices.Tx) error) error {
	s := d.s
	proof, err := servinghttp.Credential(ctx)
	if err != nil {
		return currentCommandAPIError(err)
	}
	attrs, err := d.attributes(ctx, proof, verbs)
	if err != nil {
		return currentCommandAPIError(err)
	}
	ctx = servinghttp.WithRecapture(ctx)
	var command *deviceCommand
	_, err = s.recaptureCommand(ctx, func(began *bool) (bool, error) {
		var attempt context.Context
		attempt, command = d.command(ctx, fn)
		return s.currentAuthCommandOnce(attempt, func(ctx context.Context, tx *sqlite.CommandTx, deps servingauth.Dependencies) error {
			*began = true
			servinghttp.MarkDispatched(ctx)
			s.dispatchHook(ctx)
			principal, err := servingauth.ReauthorizeCurrentAllWithClock(ctx, tx, deps, proof, attrs, s.opts.Now)
			if err != nil {
				return err
			}
			ctx = store.WithActor(ctx, audit.Actor{Kind: string(principal.Kind), Name: principal.Name, ID: principal.ID}.String())
			return command.body(ctx, s, tx)
		}, nil)
	})
	if err != nil {
		return command.result(ctx, d.logger, err)
	}
	s.wakeAfterCommand(ctx)
	if target, changed := command.chain.Receipt(); changed {
		wait, cancel := context.WithTimeout(ctx, deviceAdminWait)
		defer cancel()
		// Committed: an answer that comes before the publication is still right.
		_ = d.await(wait, target)
	}
	return nil
}

// attributes are what the principal has to hold at the commit: devices.<verb> for the
// whole server, and own at the scope at which he holds it.
func (d *servingDevices) attributes(ctx context.Context, proof servingauth.Credential, verbs []string) ([]rbac.Attributes, error) {
	out := make([]rbac.Attributes, 0, len(verbs))
	for _, verb := range verbs {
		attrs := rbac.Attributes{Resource: "devices", Verb: verb, Scope: rbac.Scope{Kind: rbac.ScopeCluster}}
		if verb == "own" {
			view, err := servinghttp.Component[*servingauth.View](ctx, "auth")
			if err != nil {
				return nil, err
			}
			principal, err := view.Authenticate(ctx, proof, d.s.opts.Now())
			if err != nil {
				return nil, err
			}
			if attrs, err = d.ownScope(view, principal, attrs); err != nil {
				return nil, err
			}
		}
		out = append(out, attrs)
	}
	return out, nil
}

func (d *servingDevices) ownScope(view *servingauth.View, principal auth.Principal, attrs rbac.Attributes) (rbac.Attributes, error) {
	bindings, err := rbac.ParseBindings(d.s.opts.Config.RBAC.Bindings)
	if err != nil {
		return attrs, err
	}
	return servingHTTPAnyScope(view, principal, bindings, attrs, d.s.opts.Now())
}

// runAgent runs a command of a machine. The machine waits until this node serves the
// result, because its next request is a DNS query with the new credential.
func (d *servingDevices) runAgent(ctx context.Context, fn func(context.Context, devices.Tx) error) error {
	if err := d.primaryRequired(); err != nil {
		return err
	}
	c := &deviceCommand{fn: fn, request: ctx, done: make(chan struct{})}
	if err := d.group.run(ctx, c); err != nil {
		return deviceBusy()
	}
	repeated := errors.Is(c.failed, devices.ErrUnchanged)
	if repeated {
		c.target, c.changed = d.s.opts.Store.Authority(), true
	}
	if c.err != nil && !repeated || !c.changed {
		return c.result(ctx, d.logger, c.err)
	}
	if d.await(ctx, c.target) != nil {
		return deviceOutcomeUnknown()
	}
	return c.result(ctx, d.logger, c.err)
}

// errDeviceGroupBroken is the error of a command whose transaction ended in a way that
// nobody foresaw.
var errDeviceGroupBroken = errors.New("devices: the transaction of the command was interrupted")

// commitAgents carries out the commands of several machines in one transaction. Every commit
// writes and checks the complete image of the store, so with thousands of devices a commit
// for each of them would take minutes where one takes a second (dev-docs/device-agent.md 18).
func (d *servingDevices) commitAgents(commands []*deviceCommand) (replication.Authority, bool) {
	// It is the work of many requests, and none of them may end it.
	ctx, cancel := context.WithTimeout(store.WithActor(context.Background(), deviceAgentActor), deviceCommitTimeout) //nolint:contextcheck // see above
	defer cancel()
	return commitCommands(commands, func(run func(context.Context, *config.Config, *sqlite.CommandTx) error) (replication.Authority, bool, error) {
		chain := d.s.providers.NewChain()
		err := d.s.systemCommand(providercoordinator.WithChain(ctx, chain), func(ctx context.Context, tx *sqlite.CommandTx) error {
			cfg, err := d.s.commandSettings(ctx, tx)
			if err != nil {
				return err
			}
			return run(ctx, cfg, tx)
		})
		target, changed := chain.Receipt()
		return target, changed, err
	})
}

// commitCommands sets the results of commands and closes their done channels. transact calls
// run in a transaction and returns what the transaction installed. It returns the last of these.
//
// A command that changes nothing leaves the others alone. One that fails after it wrote
// something cannot be taken back by itself: the others run again without it.
func commitCommands(commands []*deviceCommand, transact func(run func(context.Context, *config.Config, *sqlite.CommandTx) error) (replication.Authority, bool, error)) (last replication.Authority, changed bool) {
	for _, c := range commands {
		c.err = errDeviceGroupBroken
		defer close(c.done)
	}
	for len(commands) > 0 {
		for _, c := range commands {
			c.failed, c.staged = nil, false
		}
		var broken *deviceCommand
		target, installed, err := transact(func(ctx context.Context, cfg *config.Config, tx *sqlite.CommandTx) (err error) {
			broken, err = runCommands(ctx, cfg, newDeviceTx(tx), commands)
			return err
		})
		if installed {
			last, changed = target, true
		}
		if broken == nil {
			for _, c := range commands {
				c.err, c.target, c.changed = err, target, installed
			}
			break
		}
		broken.err = err
		commands = slices.DeleteFunc(slices.Clone(commands), func(c *deviceCommand) bool { return c == broken })
	}
	return last, changed
}

// runCommands runs commands one after another in tx. broken is the one whose error the
// transaction does not survive.
func runCommands(ctx context.Context, cfg *config.Config, tx *deviceTx, commands []*deviceCommand) (broken *deviceCommand, err error) {
	staged := false
	for _, c := range commands {
		err := c.run(requestValues{Context: ctx, request: c.request}, cfg, tx)
		switch {
		case err == nil:
			staged = true
		case tx.wrote || !errors.Is(err, devices.ErrUnchanged):
			return c, err
		}
	}
	if !staged {
		return nil, devices.ErrUnchanged
	}
	return nil, nil
}

// requestValues is the context of a transaction with the values of one of its requests.
type requestValues struct {
	context.Context
	request context.Context //nolint:containedctx // only for its values
}

// Value implements context.Context.
func (c requestValues) Value(key any) any {
	if v := c.Context.Value(key); v != nil || c.request == nil {
		return v
	}
	return c.request.Value(key)
}

func (d *servingDevices) runBackground(ctx context.Context, fn func(context.Context, devices.Tx) error) error {
	attempt, command := d.command(store.WithActor(ctx, deviceJanitorActor), fn)
	err := d.s.systemCommand(attempt, func(ctx context.Context, tx *sqlite.CommandTx) error { return command.body(ctx, d.s, tx) })
	return command.result(ctx, d.logger, err)
}

func deviceBusy() error {
	e := &api.Error{Status: http.StatusServiceUnavailable, Body: api.ErrorBody{Key: api.KeyUnavailable, Message: "this node is still publishing earlier enrollments", Hint: "send the same request again"}}
	e.GetHeaders().Set("Retry-After", "5")
	return e
}

// primaryRequired refuses a command of a machine on a follower. The handler has sent it to
// the primary before; this is for a node that lost its role in between.
func (d *servingDevices) primaryRequired() error {
	if a, blocked := d.s.opts.Store.ServingAuthority(); !blocked && a.Mode == replication.Follower {
		return api.PrimaryRequired(a.Term.PrimaryName)
	}
	return nil
}

// serves reports whether this node answers queries with everything up to target. An
// authority of another term never comes back, so nobody waits for it: gone is then true.
func (d *servingDevices) serves(target replication.Authority) (served, gone bool) {
	lease, err := d.s.publisher.Capture()
	if err != nil {
		return false, errors.Is(err, serving.ErrClosed)
	}
	defer lease.Release()
	token, err := lease.SourceToken()
	if err != nil {
		return false, false
	}
	have := token.Authority()
	if now, _ := d.s.opts.Store.ServingAuthority(); !now.Term.Same(target.Term) {
		return false, true
	}
	return have.Term.Same(target.Term) && have.Installed.Revision >= target.Installed.Revision, false
}

// await returns when this node serves target.
func (d *servingDevices) await(ctx context.Context, target replication.Authority) error {
	return awaitServed(ctx, d.s.publisher.Subscribe, func() (bool, bool) { return d.serves(target) })
}

func awaitServed(ctx context.Context, changed func() <-chan struct{}, served func() (served, gone bool)) error {
	for {
		next := changed()
		switch ok, gone := served(); {
		case ok:
			return nil
		case gone:
			return serving.ErrSuperseded
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-next:
		}
	}
}

const (
	// deviceGroupWindow is how long commits are collected into one publication.
	deviceGroupWindow = time.Second
	// deviceGroupSize bounds the commands of machines in one transaction, which keeps
	// other writers out for so long.
	deviceGroupSize = 100
	// deviceGroupYield is how long the next group waits for administrators at most. It is
	// as long as their requests wait for a publication (servingHTTPCaptureWait).
	deviceGroupYield = 2 * time.Second
	// deviceCommitTimeout bounds one transaction. No machine waits longer.
	deviceCommitTimeout = 20 * time.Second
)

// deviceCommitGroup keeps a row of enrollments from starving the publication
// (dev-docs/device-agent.md 18). Two things cost with every device of the server: a commit,
// and the publication, which every commit makes obsolete while it is prepared. The commands
// of machines that arrive during a commit therefore share the next one, and commits go on for
// a moment only; then the next one waits until this node serves the last.
//
// The request of an administrator belongs to one publication and is refused when another
// commit comes before its own, so without a rule for them they would lose against machines
// that enroll without a break. While such a request is under way a group therefore ends
// early, and the next one begins when it has its answer. Administrators do not wait here.
type deviceCommitGroup struct {
	// commit runs commands and closes the done channel of each. It returns what it installed.
	commit func([]*deviceCommand) (replication.Authority, bool)
	// served reports whether this node serves an authority, or never will.
	served  func(replication.Authority) (served, gone bool)
	changed func() <-chan struct{}
	window  time.Duration
	admins  adminRequests

	mu      sync.Mutex
	waiting []*deviceCommand

	turn  chan struct{} // held from enter to leave
	once  sync.Once
	open  bool
	first time.Time // commit of the open group
	last  replication.Authority
}

// run returns when c has been carried out, by this request or by another one. After an error
// it was not, and never will be.
func (g *deviceCommitGroup) run(ctx context.Context, c *deviceCommand) error {
	g.mu.Lock()
	g.waiting = append(g.waiting, c)
	g.mu.Unlock()
	for {
		mine, err := g.enter(ctx, c.done)
		if err != nil {
			if g.withdraw(c) {
				return err
			}
			<-c.done // its transaction has begun
			return nil
		}
		if !mine {
			return nil
		}
		g.lead()
	}
}

// lead carries out what is waiting. The caller has the turn, and loses it.
func (g *deviceCommitGroup) lead() {
	var target replication.Authority
	var changed bool
	defer func() { g.leave(target, changed) }()
	g.mu.Lock()
	n := min(len(g.waiting), deviceGroupSize)
	commands := slices.Clone(g.waiting[:n])
	g.waiting = slices.Delete(g.waiting, 0, n)
	g.mu.Unlock()
	if n > 0 {
		target, changed = g.commit(commands)
	}
}

// withdraw takes back a command that has not begun.
func (g *deviceCommitGroup) withdraw(c *deviceCommand) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.Index(g.waiting, c)
	if i < 0 {
		return false
	}
	g.waiting = slices.Delete(g.waiting, i, i+1)
	return true
}

// enter waits for the turn to commit, or for done. The caller calls leave when mine is true.
func (g *deviceCommitGroup) enter(ctx context.Context, done <-chan struct{}) (mine bool, err error) {
	g.once.Do(func() { g.turn = make(chan struct{}, 1) })
	select {
	case g.turn <- struct{}{}:
	case <-done:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case <-done: // both were ready
		<-g.turn
		return false, nil
	default:
	}
	if g.open {
		if time.Since(g.first) < g.window && !g.admins.any() {
			return true, nil
		}
		if err := awaitServed(ctx, g.changed, func() (bool, bool) { return g.served(g.last) }); err != nil && !errors.Is(err, serving.ErrSuperseded) {
			<-g.turn
			return false, err
		}
		g.open = false
	}
	g.admins.settle(ctx, deviceGroupYield)
	return true, nil
}

func (g *deviceCommitGroup) leave(committed replication.Authority, changed bool) {
	if changed {
		if !g.open {
			g.open, g.first = true, time.Now()
		}
		g.last = committed
	}
	<-g.turn
}

// adminRequests are the requests to the API that may change something and have no answer yet.
type adminRequests struct {
	mu      sync.Mutex
	running map[chan struct{}]struct{} // each is closed when its request has ended
}

// track is the middleware around next that knows of them. It belongs outside of the one that
// captures the publication, because a request waits there as well.
func (a *adminRequests) track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		ended := make(chan struct{})
		a.mu.Lock()
		if a.running == nil {
			a.running = map[chan struct{}]struct{}{}
		}
		a.running[ended] = struct{}{}
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			delete(a.running, ended)
			a.mu.Unlock()
			close(ended)
		}()
		next.ServeHTTP(w, r)
	})
}

// any reports whether there is one.
func (a *adminRequests) any() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.running) > 0
}

// settle returns when the requests that run now have ended, or when limit is over. It does
// not wait for later ones, so that a row of them does not stop the machines.
func (a *adminRequests) settle(ctx context.Context, limit time.Duration) {
	a.mu.Lock()
	running := slices.Collect(maps.Keys(a.running))
	a.mu.Unlock()
	if len(running) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for _, ended := range running {
		select {
		case <-ended:
		case <-ctx.Done():
			return
		}
	}
}
