package devices

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/store"
)

const (
	kindDevice = store.Kind(devicev1.KindDevice)
	kindToken  = store.Kind(devicev1.KindDeviceToken)
	kindGroup  = store.Kind("ClientGroup")
)

// Two facts about a pending device that its record has no field for. Both leave with
// the approval or activation.
const (
	// sourceAnnotation is the address that started a browser enrollment, for the page
	// that confirms the code and for the limit of open ones per source.
	sourceAnnotation = "kudurru.io/device-source"
	// replaceAnnotation is "true" when the token asked to replace the old record of
	// the same machine; that happens at the approval, when the token may be gone.
	replaceAnnotation = "kudurru.io/device-replace"
)

// objects is what Tx and Reader have in common.
type objects interface {
	Get(ctx context.Context, key store.Key, into store.Object) error
	List(ctx context.Context, kind store.Kind, opts store.ListOptions) (store.ObjectList, error)
}

// ErrUnchanged is the error of a command that changed nothing. The Runner takes the
// command back, so that it neither commits nor makes a publication, and returns the
// error as it is.
var ErrUnchanged = errors.New("devices: nothing changed")

// work is one run of one command. It reads the devices and the tokens once and keeps
// its copies in step with what it writes.
type work struct {
	s       *Service
	tx      Tx
	cfg     *config.Config
	now     time.Time
	actor   audit.Actor
	address string // of the machine, for the audit events of an agent
	changed bool

	devices []*devicev1.Device
	tokens  []*devicev1.DeviceToken
}

// begin starts a run in tx.
func (s *Service) begin(ctx context.Context, tx Tx) (*work, error) {
	cfg, err := s.opts.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("devices: read the settings: %w", err)
	}
	return &work{s: s, tx: tx, cfg: cfg, now: s.now()}, nil
}

// now is the clock in whole seconds, the resolution of every stored time.
func (s *Service) now() time.Time { return s.opts.Now().UTC().Truncate(time.Second) }

// readDevices returns every stored device. The objects can be shared; whoever changes
// one makes a copy first.
func readDevices(ctx context.Context, from objects) ([]*devicev1.Device, error) {
	list, err := from.List(ctx, kindDevice, store.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("devices: list the devices: %w", err)
	}
	out := make([]*devicev1.Device, 0, len(list.Items))
	for _, o := range list.Items {
		if d, ok := o.(*devicev1.Device); ok {
			out = append(out, d)
		}
	}
	return out, nil
}

func readTokens(ctx context.Context, from objects) ([]*devicev1.DeviceToken, error) {
	list, err := from.List(ctx, kindToken, store.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("devices: list the enrollment tokens: %w", err)
	}
	out := make([]*devicev1.DeviceToken, 0, len(list.Items))
	for _, o := range list.Items {
		if t, ok := o.(*devicev1.DeviceToken); ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// loadDevices reads the devices of this run once.
func (w *work) loadDevices(ctx context.Context) error {
	if w.devices != nil {
		return nil
	}
	list, err := readDevices(ctx, w.tx)
	w.devices = list
	return err
}

func (w *work) loadTokens(ctx context.Context) error {
	if w.tokens != nil {
		return nil
	}
	list, err := readTokens(ctx, w.tx)
	w.tokens = list
	return err
}

// device returns a device of this run by its ID, or nil. A browser enrollment whose
// code expired is no device any more, also before the janitor has removed it.
func (w *work) device(id string) *devicev1.Device {
	for _, d := range w.devices {
		if d.Name == id && !d.Lapsed(w.now) {
			return d
		}
	}
	return nil
}

// credential returns the device that holds a credential ID, and the credential.
func (w *work) credential(id string) (*devicev1.Device, *devicev1.DeviceCredential) {
	for _, d := range w.devices {
		if c := credentialOf(d, id); c != nil && !d.Lapsed(w.now) {
			return d, c
		}
	}
	return nil, nil
}

func credentialOf(d *devicev1.Device, id string) *devicev1.DeviceCredential {
	for i := range d.Spec.Credentials {
		if d.Spec.Credentials[i].ID == id {
			return &d.Spec.Credentials[i]
		}
	}
	return nil
}

// taken reports whether a credential ID is in use: by a credential, or as the ID of a
// device whose first credential was replaced long ago.
func (w *work) taken(id string) bool {
	d, _ := w.credential(id)
	return d != nil || w.device(id) != nil
}

// counted is the number of seats in use, without the devices in except.
func (w *work) counted(except []*devicev1.Device) int {
	n := 0
	for _, d := range w.devices {
		if d.Counts() && !slices.Contains(except, d) {
			n++
		}
	}
	return n
}

// sameMachine returns the devices that say they are the same machine. Both sides are
// claims: this frees the record of a reimaged laptop and proves nothing. A device that an
// administrator has disabled is never one of them: its user keeps an account that may make
// tokens, and enrolling the laptop once more would remove the record that locks it out
// (5.9.2). The new device then takes a seat beside it.
func (w *work) sameMachine(machine, platform, except string) []*devicev1.Device {
	var out []*devicev1.Device
	for _, d := range w.devices {
		if machine != "" && d.Spec.MachineHash == machine && d.Spec.Platform == platform && d.Name != except &&
			d.Spec.State != devicev1.StateDisabled && editable(d) {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b *devicev1.Device) int {
		return cmp.Or(b.Spec.EnrolledAt.Compare(a.Spec.EnrolledAt.Time), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// editable is false for a device that comes from a file: the file would bring back
// what a command changed.
func editable(d *devicev1.Device) bool {
	m := store.ManagedBy(d)
	return m == "" || m == store.ManagerAPI
}

// put writes a device. The stored object replaces the one of this run.
func (w *work) put(ctx context.Context, d *devicev1.Device) (*devicev1.Device, error) {
	opts := store.ApplyOptions{Manager: store.ManagerAPI, ExpectedResourceVersion: d.ResourceVersion, CreateOnly: d.ResourceVersion == ""}
	if err := d.Validate(); err != nil {
		return nil, fmt.Errorf("devices: refuse to store a device: %w", err)
	}
	w.changed = true
	stored, err := w.tx.Apply(ctx, d, opts)
	if err != nil {
		return nil, fmt.Errorf("devices: store device %s: %w", d.Name, err)
	}
	out, ok := stored.(*devicev1.Device)
	if !ok {
		return nil, fmt.Errorf("devices: the store returned %T for device %s", stored, d.Name)
	}
	w.devices = replace(w.devices, out)
	return out, nil
}

func (w *work) putToken(ctx context.Context, t *devicev1.DeviceToken) (*devicev1.DeviceToken, error) {
	opts := store.ApplyOptions{Manager: store.ManagerAPI, ExpectedResourceVersion: t.ResourceVersion, CreateOnly: t.ResourceVersion == ""}
	if err := t.Validate(); err != nil {
		return nil, fmt.Errorf("devices: refuse to store an enrollment token: %w", err)
	}
	w.changed = true
	stored, err := w.tx.Apply(ctx, t, opts)
	if err != nil {
		return nil, fmt.Errorf("devices: store enrollment token %s: %w", t.Name, err)
	}
	out, ok := stored.(*devicev1.DeviceToken)
	if !ok {
		return nil, fmt.Errorf("devices: the store returned %T for enrollment token %s", stored, t.Name)
	}
	w.tokens = replace(w.tokens, out)
	return out, nil
}

func replace[T metav1.Object](list []T, one T) []T {
	out := slices.Clone(list)
	for i := range out {
		if out[i].GetName() == one.GetName() {
			out[i] = one
			return out
		}
	}
	return append(out, one)
}

// release makes every token forget these credentials. A token recognizes the request
// that used it last by LastDevice and does not ask for a use then (5.9.2). A
// credential that left its device must not come back this way: that is what keeps a
// revoked laptop out, and a copied credential after a re-enrollment.
func (w *work) release(ctx context.Context, ids ...string) error {
	if err := w.loadTokens(ctx); err != nil {
		return err
	}
	for _, t := range w.tokens {
		if t.Spec.LastDevice == "" || !slices.Contains(ids, t.Spec.LastDevice) {
			continue
		}
		t = t.DeepCopy()
		t.Spec.LastDevice = ""
		if _, err := w.putToken(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// remove deletes a device, after its tokens have forgotten it.
func (w *work) remove(ctx context.Context, d *devicev1.Device) error {
	ids := []string{d.Name}
	for _, c := range d.Spec.Credentials {
		ids = append(ids, c.ID)
	}
	if err := w.release(ctx, ids...); err != nil {
		return err
	}
	w.changed = true
	err := w.tx.Delete(ctx, store.Key{Kind: kindDevice, Name: d.Name}, store.DeleteOptions{
		Manager: store.ManagerAPI, ExpectedUID: string(d.UID), ExpectedResourceVersion: d.ResourceVersion,
	})
	if err = goneIsConflict(err); err != nil {
		return fmt.Errorf("devices: remove device %s: %w", d.Name, err)
	}
	w.devices = slices.DeleteFunc(slices.Clone(w.devices), func(o *devicev1.Device) bool { return o.Name == d.Name })
	return nil
}

func (w *work) removeToken(ctx context.Context, t *devicev1.DeviceToken) error {
	w.changed = true
	err := w.tx.Delete(ctx, store.Key{Kind: kindToken, Name: t.Name}, store.DeleteOptions{
		Manager: store.ManagerAPI, ExpectedUID: string(t.UID), ExpectedResourceVersion: t.ResourceVersion,
	})
	if err = goneIsConflict(err); err != nil {
		return fmt.Errorf("devices: remove enrollment token %s: %w", t.Name, err)
	}
	return nil
}

// goneIsConflict: this run has read the object, so when it is gone at the deletion
// another replica was faster. That is a conflict like a change, and the command runs
// again with what is there now.
func goneIsConflict(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: %w", store.ErrConflict, err)
	}
	return err
}

// name returns the slug for a new device: base, or base-2, base-3 and so on. keep is a
// device that may have the name already.
func (w *work) name(base, keep string) string {
	used := map[string]bool{}
	for _, d := range w.devices {
		if d.Name != keep && !d.Lapsed(w.now) {
			used[d.Spec.Name] = true
		}
	}
	name := base
	for n := 2; used[name]; n++ {
		tail := "-" + strconv.Itoa(n)
		name = strings.TrimRight(base[:min(len(base), deviceproto.MaxName-len(tail))], "-") + tail
	}
	return name
}

// nameTaken reports whether another device has the name.
func (w *work) nameTaken(name, except string) bool { return w.name(name, except) != name }

// sweep removes the lapsed browser enrollments that hold this name or one of these
// credentials, so that no two records ever do.
func (w *work) sweep(ctx context.Context, name string, credentials ...string) error {
	for _, d := range w.devices {
		if !d.Lapsed(w.now) {
			continue
		}
		clash := d.Spec.Name == name || slices.Contains(credentials, d.Name)
		for _, c := range d.Spec.Credentials {
			clash = clash || slices.Contains(credentials, c.ID)
		}
		if clash {
			if err := w.remove(ctx, d); err != nil {
				return err
			}
		}
	}
	return nil
}

// slug makes the name of a device from a host name (5.9.2).
func slug(hostname string) string {
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(hostname) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			dash = true
			continue
		}
		if dash && b.Len() > 0 {
			b.WriteByte('-')
		}
		dash = false
		b.WriteRune(c)
	}
	s := b.String()
	s = strings.TrimRight(s[:min(len(s), deviceproto.MaxName)], "-")
	if s == "" {
		return "device"
	}
	return s
}

// cut shortens a text to a number of characters.
func cut(s string, limit int) string {
	n := 0
	for i := range s {
		if n == limit {
			return s[:i]
		}
		n++
	}
	return s
}

// same compares a presented digest with a stored one in constant time. An unknown ID
// compares with an empty digest and takes the same time.
func same(presented, stored string) bool {
	a, okA := devicecred.ParseDigest(presented)
	b, okB := devicecred.ParseDigest(stored)
	if !okB {
		b = [sha256.Size]byte{}
	}
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1 && okA && okB
}

// record writes one audit event about a device or a token.
func (w *work) record(ctx context.Context, action string, before, after described, reason string) error {
	e := audit.Event{Actor: w.actor, Action: action, Result: audit.ResultSuccess, Reason: reason, Request: audit.Request{IP: w.address}}
	for _, o := range []described{before, after} {
		if o != nil {
			e.Resource = audit.Resource{Kind: devicev1.KindDevice, Name: o.GetName()}
			if _, ok := o.(*devicev1.DeviceToken); ok {
				e.Resource.Kind = devicev1.KindDeviceToken
			}
		}
	}
	if before != nil {
		e.Before = before.AuditDocument()
	}
	if after != nil {
		e.After = after.AuditDocument()
	}
	w.changed = true
	if err := w.tx.RecordAudit(ctx, e); err != nil {
		return fmt.Errorf("devices: record %s: %w", action, err)
	}
	return nil
}

// described is a Device or a DeviceToken; its document holds no digest.
type described interface {
	metav1.Object
	AuditDocument() json.RawMessage
}

// groupOf returns the client group that applies to a device in the same way as the
// policy index does: its own, else default/default, else none. A group that is
// switched off counts as missing.
func (s *Service) groupOf(ctx context.Context, from objects, name string) (*v1alpha1.ClientGroup, error) {
	for _, n := range []string{name, s.opts.DefaultNamespace + "/" + defaultGroupName} {
		g, err := getGroup(ctx, from, n)
		if err != nil {
			return nil, err
		}
		if g != nil && !v1alpha1.IsDisabled(g) {
			return g, nil
		}
	}
	return nil, nil
}

// getGroup returns the group "namespace/name", or nil when there is none.
func getGroup(ctx context.Context, from objects, name string) (*v1alpha1.ClientGroup, error) {
	namespace, name, _ := strings.Cut(name, "/")
	g := &v1alpha1.ClientGroup{}
	err := from.Get(ctx, store.Key{Kind: kindGroup, Namespace: namespace, Name: name}, g)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("devices: read client group %s/%s: %w", namespace, name, err)
	}
	return g, nil
}

// settingsOf returns the agent settings of the group that applies, nil for all
// defaults.
func (s *Service) settingsOf(ctx context.Context, from objects, group string) (*v1alpha1.DeviceSettings, error) {
	g, err := s.groupOf(ctx, from, group)
	if g == nil || err != nil {
		return nil, err
	}
	return g.Spec.Devices, nil
}

// hexDigest is a digest as it is stored and forwarded.
func hexDigest(sum [sha256.Size]byte) string { return hex.EncodeToString(sum[:]) }
