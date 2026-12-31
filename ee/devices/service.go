package devices

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
)

var _ api.Devices = (*Service)(nil)

// The permissions devices.<verb> (dev-docs/device-agent.md 8.4).
const (
	verbWrite   = "write"
	verbDelete  = "delete"
	verbEnroll  = "enroll"
	verbApprove = "approve"
	verbOwn     = "own"
)

func invalid(format string, args ...any) error {
	return api.DeviceError(http.StatusBadRequest, api.KeyInvalid, fmt.Sprintf(format, args...), "", 0)
}

func notFound(what string) error {
	return api.DeviceError(http.StatusNotFound, api.KeyNotFound, what+" not found", "", 0)
}

func conflict(message, hint string) error {
	return api.DeviceError(http.StatusConflict, api.KeyConflict, message, hint, 0)
}

func changedMeanwhile(what string) error {
	return conflict(what+" was changed meanwhile", "load it again and repeat the change")
}

// change runs one administrative command and turns its error into the answer. fn starts
// from nothing each time it is called.
func (s *Service) change(ctx context.Context, verbs []string, fn func(context.Context, *work) error) error {
	err := s.opts.Runner.Run(ctx, Command{Verbs: verbs}, func(ctx context.Context, tx Tx) error {
		w, err := s.begin(ctx, tx)
		if err != nil {
			return err
		}
		if err := w.loadDevices(ctx); err != nil {
			return err
		}
		if err := fn(ctx, w); err != nil {
			return err
		}
		if !w.changed {
			return ErrUnchanged
		}
		return nil
	})
	return s.problem(ctx, err)
}

// problem turns an error into the *api.Error of the answer. What is not expected goes
// to the log, and the answer says only that.
func (s *Service) problem(ctx context.Context, err error) error {
	var known *api.Error
	switch {
	case err == nil, errors.Is(err, ErrUnchanged):
		return nil
	case errors.As(err, &known):
		return known
	case isLicense(err):
		return licenseProblem(err)
	case errors.Is(err, store.ErrConflict):
		return changedMeanwhile("the device")
	case errors.Is(err, devicev1.ErrInvalid):
		return invalid("%s", strings.TrimPrefix(err.Error(), "devices: "))
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.Is(err, store.ErrClosed):
		return api.DeviceError(http.StatusServiceUnavailable, api.KeyUnavailable, "the store did not answer in time", "", 5*time.Second)
	}
	s.opts.Logger.ErrorContext(ctx, "a request about managed devices failed", "error", err)
	return api.DeviceError(http.StatusInternalServerError, api.KeyInternal, "the request failed; the server log has the cause", "", 0)
}

// licenseProblem is 402 for an administrator. Its message is that of the license and
// names the numbers; an agent never gets it.
func licenseProblem(err error) error {
	hint := "revoke a device that is not used any more, or get a license for more devices (https://kudurru.io/license)"
	switch {
	case errors.Is(err, license.ErrNodeLimit):
		hint = "install a license for this many nodes on the License page, or remove nodes; disabling and revoking devices still works"
	case errors.Is(err, license.ErrFeature):
		hint = "install a license that covers managed devices on the License page; the devices that are enrolled keep working"
	}
	return api.DeviceError(http.StatusPaymentRequired, api.KeyLicense, err.Error(), hint, 0)
}

// checkNodes is the check of the license middleware for the operations it lets pass.
func (s *Service) checkNodes(ctx context.Context) error {
	return s.problem(ctx, s.opts.License.CheckNodes(ctx))
}

// ListDevices implements api.Devices.
func (s *Service) ListDevices(ctx context.Context, filter api.DeviceFilter) (*api.DevicePage, error) {
	devices, err := readDevices(ctx, s.opts.Reader)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	status := s.fleet(ctx)
	page := &api.DevicePage{Items: []api.DeviceInfo{}, Enrollment: s.seats(devices), Nodes: status.nodes, Partial: status.partial}
	limit := filter.Limit
	if limit <= 0 || limit > api.MaxDevicePage {
		limit = api.DefaultDevicePage
	}
	last := ""
	for _, d := range sorted(devices) {
		if position(d) <= filter.After || d.Lapsed(s.now()) || !selected(d, filter) {
			continue
		}
		if len(page.Items) == limit {
			page.Next = last
			break
		}
		page.Items = append(page.Items, status.info(d))
		last = position(d)
	}
	return page, nil
}

// position is the place of a device in the list. The space sorts before every character
// of a name, so laptop comes before laptop-2.
func position(d *devicev1.Device) string { return d.Spec.Name + " " + d.Name }

func sorted(devices []*devicev1.Device) []*devicev1.Device {
	out := slices.Clone(devices)
	slices.SortFunc(out, func(a, b *devicev1.Device) int { return cmp.Compare(position(a), position(b)) })
	return out
}

func selected(d *devicev1.Device, f api.DeviceFilter) bool {
	if f.State != "" && f.State != string(d.Spec.State) || f.Group != "" && f.Group != d.Spec.Group {
		return false
	}
	q := strings.ToLower(f.Query)
	return q == "" || slices.ContainsFunc([]string{d.Name, d.Spec.Name, d.Spec.DisplayName, d.Spec.Owner}, func(v string) bool {
		return strings.Contains(strings.ToLower(v), q)
	})
}

// stored reads one device from what this node serves.
func (s *Service) stored(ctx context.Context, id string) (*devicev1.Device, error) {
	d := &devicev1.Device{}
	err := s.opts.Reader.Get(ctx, store.Key{Kind: kindDevice, Name: id}, d)
	if errors.Is(err, store.ErrNotFound) || err == nil && d.Lapsed(s.now()) {
		return nil, notFound("device")
	}
	return d, s.problem(ctx, err)
}

// GetDevice implements api.Devices.
func (s *Service) GetDevice(ctx context.Context, id string) (*api.DeviceInfo, error) {
	d, err := s.stored(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.describe(ctx, d), nil
}

func (s *Service) describe(ctx context.Context, d *devicev1.Device) *api.DeviceInfo {
	info := s.fleet(ctx).info(d)
	return &info
}

// RemovalCode implements api.Devices.
func (s *Service) RemovalCode(ctx context.Context, id string) (string, error) {
	d, err := s.stored(ctx, id)
	if err != nil {
		return "", err
	}
	return deviceproto.RemovalCode(s.removalKey, d.Name), nil
}

// UpdateDevice implements api.Devices.
func (s *Service) UpdateDevice(ctx context.Context, id string, change api.DeviceUpdate) (*api.DeviceInfo, error) {
	disable := change.State != nil && *change.State == string(devicev1.StateDisabled)
	if !disable || change.Name != nil || change.DisplayName != nil || change.Owner != nil || change.Group != nil {
		if err := s.checkNodes(ctx); err != nil {
			return nil, err
		}
	}
	var out *devicev1.Device
	err := s.change(ctx, []string{verbWrite}, func(ctx context.Context, w *work) error {
		d, err := w.target(id, change.UID)
		if err != nil {
			return err
		}
		if d.ResourceVersion != change.ResourceVersion {
			return changedMeanwhile("the device")
		}
		out, err = w.update(ctx, d, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.describe(ctx, out), nil
}

// target returns the device an administrator means, when he may change it. An empty uid
// is not checked.
func (w *work) target(id, uid string) (*devicev1.Device, error) {
	d := w.device(id)
	switch {
	case d == nil:
		return nil, notFound("device")
	case uid != "" && string(d.UID) != uid:
		return nil, changedMeanwhile("the device")
	case !editable(d):
		return nil, conflict("this device is managed by "+store.ManagedBy(d), "change it there")
	}
	return d, nil
}

func (w *work) update(ctx context.Context, before *devicev1.Device, change api.DeviceUpdate) (*devicev1.Device, error) {
	d := before.DeepCopy()
	set := func(to *string, v *string) {
		if v != nil {
			*to = *v
		}
	}
	if change.Name != nil && w.nameTaken(*change.Name, d.Name) {
		return nil, conflict("another device has the name "+*change.Name, "choose another name")
	}
	if change.Group != nil && *change.Group != d.Spec.Group {
		if err := w.checkGroup(ctx, *change.Group); err != nil {
			return nil, err
		}
	}
	set(&d.Spec.Name, change.Name)
	set(&d.Spec.DisplayName, change.DisplayName)
	set(&d.Spec.Owner, change.Owner)
	set(&d.Spec.Group, change.Group)
	edited := d.Spec.Name != before.Spec.Name || d.Spec.DisplayName != before.Spec.DisplayName || d.Spec.Owner != before.Spec.Owner || d.Spec.Group != before.Spec.Group
	action := ""
	if change.State != nil && *change.State != string(d.Spec.State) {
		if d.Spec.State == devicev1.StatePending {
			return nil, conflict("this device waits for its approval", "approve or revoke it")
		}
		d.Spec.State = devicev1.DeviceState(*change.State)
		action = "device.enable"
		if d.Spec.State == devicev1.StateDisabled {
			action = "device.disable"
		}
	}
	if !edited && action == "" {
		return before, nil
	}
	stored, err := w.put(ctx, d)
	if err != nil {
		return nil, err
	}
	if action != "" {
		if err := w.record(ctx, action, before, stored, ""); err != nil {
			return nil, err
		}
	}
	if edited {
		if err := w.record(ctx, "device.update", before, stored, ""); err != nil {
			return nil, err
		}
	}
	return stored, nil
}

// checkGroup refuses a client group that does not exist. A device whose group is
// deleted later stays filtered by the default group.
func (w *work) checkGroup(ctx context.Context, name string) error {
	if !devicev1.ValidGroup(name) {
		return invalid("group: %q is not namespace/name", name)
	}
	g, err := getGroup(ctx, w.tx, name)
	if err == nil && g == nil {
		return invalid("group: the client group %s does not exist; create it under Filtering > Groups, or with kudurru apply", name)
	}
	return err
}

// RevokeDevice implements api.Devices.
func (s *Service) RevokeDevice(ctx context.Context, id string) error {
	err := s.change(ctx, []string{verbDelete}, func(ctx context.Context, w *work) error {
		d, err := w.target(id, "")
		if err != nil {
			return err
		}
		return w.revoke(ctx, d)
	})
	if err == nil {
		s.opts.Forget(id)
	}
	return err
}

func (w *work) revoke(ctx context.Context, d *devicev1.Device) error {
	if err := w.remove(ctx, d); err != nil {
		return err
	}
	return w.record(ctx, "device.revoke", d, nil, "")
}

// ApproveDevice implements api.Devices.
func (s *Service) ApproveDevice(ctx context.Context, id string, approval api.DeviceApproval, by api.DeviceCaller) (*api.DeviceInfo, error) {
	var out *devicev1.Device
	err := s.change(ctx, []string{verbApprove}, func(ctx context.Context, w *work) error {
		d, err := w.target(id, approval.UID)
		if err != nil {
			return err
		}
		out, err = w.approve(ctx, d, approval, by)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.describe(ctx, out), nil
}

func (w *work) approve(ctx context.Context, before *devicev1.Device, approval api.DeviceApproval, by api.DeviceCaller) (*devicev1.Device, error) {
	switch {
	case before.Spec.State != devicev1.StatePending:
		return nil, conflict("this device does not wait for an approval", "")
	case before.Spec.Activation != nil:
		// Nobody has said yet whose machine it is.
		return nil, conflict("nobody has confirmed the code of this device yet", "the person at the device opens the activation page and enters the code that the agent shows")
	}
	d := before.DeepCopy()
	if approval.Owner != nil {
		d.Spec.Owner = *approval.Owner
	}
	if approval.Group != nil {
		if err := w.checkGroup(ctx, *approval.Group); err != nil {
			return nil, err
		}
		d.Spec.Group = *approval.Group
	}
	old, err := w.seat(ctx, d)
	if err != nil {
		return nil, err
	}
	switch {
	case approval.Name != nil:
		d.Spec.Name = *approval.Name
		if slices.ContainsFunc(w.devices, func(o *devicev1.Device) bool {
			return o.Spec.Name == d.Spec.Name && o.Name != d.Name && !slices.Contains(old, o) && !o.Lapsed(w.now)
		}) {
			return nil, conflict("another device has the name "+d.Spec.Name, "choose another name")
		}
	case len(old) > 0:
		d.Spec.Name = old[0].Spec.Name
	}
	at := metav1.NewTime(w.now)
	d.Spec.ApprovedBy, d.Spec.ApprovedAt = principal(by), &at
	stored, err := w.activate(ctx, d, old)
	if err != nil {
		return nil, err
	}
	return stored, w.record(ctx, "device.approve", before, stored, "")
}

// seat checks that a pending device can become active. It returns the old records of
// the same machine that leave with it; their seats count as free. A record that is newer
// than the pending one stays: the machine uses the credential of its last enrollment.
func (w *work) seat(ctx context.Context, d *devicev1.Device) ([]*devicev1.Device, error) {
	var old []*devicev1.Device
	if d.Annotations[replaceAnnotation] == "true" {
		old = slices.DeleteFunc(w.sameMachine(d.Spec.MachineHash, d.Spec.Platform, d.Name), func(o *devicev1.Device) bool {
			return o.Spec.EnrolledAt.After(d.Spec.EnrolledAt.Time)
		})
	}
	return old, w.s.opts.License.CheckNew(ctx, w.tx, w.counted(old))
}

// activate stores a pending device as active.
func (w *work) activate(ctx context.Context, d *devicev1.Device, old []*devicev1.Device) (*devicev1.Device, error) {
	if err := w.sweep(ctx, d.Spec.Name); err != nil {
		return nil, err
	}
	if err := w.replaceDevices(ctx, old, d.Name); err != nil {
		return nil, err
	}
	d.Spec.State, d.Spec.Activation = devicev1.StateActive, nil
	annotate(d, sourceAnnotation, "")
	annotate(d, replaceAnnotation, "")
	return w.put(ctx, d)
}

// principal is the name of the caller as a device or token can hold it.
func principal(by api.DeviceCaller) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(by.Name, ""))
	return cut(name, devicev1.MaxOwner)
}

// BatchDevices implements api.Devices.
func (s *Service) BatchDevices(ctx context.Context, batch api.DeviceBatch, by api.DeviceCaller) (*api.Processed, error) {
	verbs := []string{verbWrite}
	switch batch.Action {
	case api.DeviceBatchApprove:
		verbs = append(verbs, verbApprove)
	case api.DeviceBatchRevoke:
		verbs = append(verbs, verbDelete)
	}
	if batch.Action != api.DeviceBatchDisable && batch.Action != api.DeviceBatchRevoke {
		if err := s.checkNodes(ctx); err != nil {
			return nil, err
		}
	}
	var out *api.Processed
	err := s.change(ctx, verbs, func(ctx context.Context, w *work) error {
		done := api.ProcessedItems{Success: []api.ProcessedItem{}, Errors: []api.ProcessedItem{}}
		if batch.Group != "" {
			if err := w.checkGroup(ctx, batch.Group); err != nil {
				return err
			}
		}
		for _, item := range batch.Items {
			err := w.batchItem(ctx, batch, item, by)
			if err == nil {
				done.Success = append(done.Success, api.ProcessedItem{Item: item.ID})
				continue
			}
			text, ok := itemProblem(err)
			if !ok {
				return err
			}
			done.Errors = append(done.Errors, api.ProcessedItem{Item: item.ID, Error: text})
		}
		out = &api.Processed{Processed: done}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if batch.Action == api.DeviceBatchRevoke {
		for _, item := range out.Processed.Success {
			s.opts.Forget(item.Item)
		}
	}
	return out, nil
}

func (w *work) batchItem(ctx context.Context, batch api.DeviceBatch, item api.DeviceBatchItem, by api.DeviceCaller) error {
	d, err := w.target(item.ID, item.UID)
	if err != nil {
		return err
	}
	var group *string
	if batch.Group != "" {
		group = &batch.Group
	}
	state := func(v devicev1.DeviceState) *string { return (*string)(&v) }
	switch batch.Action {
	case api.DeviceBatchApprove:
		_, err = w.approve(ctx, d, api.DeviceApproval{Group: group}, by)
	case api.DeviceBatchRevoke:
		err = w.revoke(ctx, d)
	case api.DeviceBatchDisable:
		_, err = w.update(ctx, d, api.DeviceUpdate{State: state(devicev1.StateDisabled)})
	case api.DeviceBatchEnable:
		_, err = w.update(ctx, d, api.DeviceUpdate{State: state(devicev1.StateActive)})
	case api.DeviceBatchMove:
		if group == nil {
			return invalid("group: required for move")
		}
		_, err = w.update(ctx, d, api.DeviceUpdate{Group: group})
	default:
		return invalid("action: %q is not known", batch.Action)
	}
	return err
}

// itemProblem is the text of an error that concerns one item only. A conflict is one on
// Kubernetes, where the other items are stored already; on SQLite the transaction is
// lost with it, and the next write or the commit says so.
func itemProblem(err error) (string, bool) {
	var known *api.Error
	switch {
	case errors.As(err, &known):
		return known.Body.Message, true
	case isLicense(err):
		return err.Error(), true
	case errors.Is(err, store.ErrConflict):
		return "the device was changed meanwhile", true
	}
	return "", false
}

// ListOwnDevices implements api.Devices.
func (s *Service) ListOwnDevices(ctx context.Context, by api.DeviceCaller) ([]api.DeviceInfo, error) {
	devices, err := readDevices(ctx, s.opts.Reader)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	status, out := s.fleet(ctx), []api.DeviceInfo{}
	for _, d := range sorted(devices) {
		if owns(by, d) && !d.Lapsed(s.now()) {
			out = append(out, status.info(d))
		}
	}
	return out, nil
}

// owns is never true for a caller without a name: a device without an owner belongs to
// nobody.
func owns(by api.DeviceCaller, d *devicev1.Device) bool {
	name := principal(by)
	return name != "" && d.Spec.Owner == name
}

// RemoveOwnDevice implements api.Devices.
func (s *Service) RemoveOwnDevice(ctx context.Context, id string, by api.DeviceCaller) error {
	err := s.change(ctx, []string{verbOwn}, func(ctx context.Context, w *work) error {
		// Before anything that would say more about a device of somebody else.
		if d := w.device(id); d == nil || !owns(by, d) {
			return notFound("device")
		}
		d, err := w.target(id, "")
		if err != nil {
			return err
		}
		// The same rules as for the agent itself (5.9.6). Without them a click in the
		// dashboard would do what the removal code is there to prevent.
		if d.Spec.State == devicev1.StateDisabled {
			return conflict("an administrator has disabled this device and keeps its record", "ask an administrator to revoke it")
		}
		locked, err := s.protected(ctx, w.tx, d)
		if err != nil {
			return err
		}
		if locked {
			return conflict("the settings of this device's group do not let it leave", "ask an administrator to revoke it")
		}
		return w.revoke(ctx, d)
	})
	if err == nil {
		s.opts.Forget(id)
	}
	return err
}
