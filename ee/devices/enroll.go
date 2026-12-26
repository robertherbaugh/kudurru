package devices

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Kinds of the audit actors that are no signed-in principals.
const (
	actorDevice = "device"
	actorToken  = "device-token"
)

// enroll is POST /enroll, with the checks in the order of dev-docs/device-agent.md
// 5.9.2. The validated body is step 1.
//
// On Kubernetes each write takes effect at once. The token is charged first and
// remembers the credential, so that a request that broke off is completed when the
// agent repeats it, and never grants an extra use.
func (w *work) enroll(ctx context.Context, c *EnrollCommand) (AgentResult, error) {
	id := c.Request.Credential.ID
	if c.Source.IsValid() {
		w.address = c.Source.Unmap().String()
	}
	if c.Format < deviceproto.FormatMin || c.Format > deviceproto.FormatMax {
		return refusal(deviceproto.ErrKeyFormatUnsupported), nil
	}

	// Step 2: the token.
	var token *devicev1.DeviceToken
	if c.Token != nil {
		w.actor = audit.Actor{Kind: actorToken, ID: c.Token.ID}
		var err error
		if token, err = w.presentedToken(ctx, *c.Token); err != nil {
			return AgentResult{}, err
		}
		if token == nil {
			return w.refuse(ctx, c, deviceproto.ErrKeyTokenInvalid, "")
		}
	} else {
		w.actor = audit.Actor{Kind: actorDevice, ID: id}
		if !w.cfg.Devices.Enrollment.Browser {
			return refusal(deviceproto.ErrKeyUnavailable), nil
		}
	}

	// Step 3: a repeated request, before the token's uses and expiry.
	if d, cred := w.credential(id); d != nil && cred.Form == devicev1.FormHeader && same(c.Request.Credential.SHA256, cred.SHA256) && enrolledWith(d, token) {
		return w.repeat(ctx, c, d, cred)
	}

	// Step 4: expiry and uses.
	charged := false
	if token != nil {
		charged = token.Spec.LastDevice == id
		switch {
		case token.Expired(w.now):
			return w.refuse(ctx, c, deviceproto.ErrKeyTokenExpired, "")
		case token.Used() && !charged:
			return w.refuse(ctx, c, deviceproto.ErrKeyTokenUsed, "")
		}
	}

	// Step 5: the credential ID exists in any other way. A lapsed browser enrollment
	// does not hold it any more.
	if w.taken(id) {
		return w.refuse(ctx, c, deviceproto.ErrKeyCredentialConflict, "")
	}
	if token != nil && token.Spec.Device != "" {
		return w.enrollAgain(ctx, c, token, charged)
	}
	return w.create(ctx, c, token, charged)
}

// enrolledWith reports whether a request with this token, or without one, can be the
// one that enrolled the device.
func enrolledWith(d *devicev1.Device, token *devicev1.DeviceToken) bool {
	if token == nil {
		return d.Spec.EnrolledVia == devicev1.ViaBrowser
	}
	return d.Spec.EnrolledVia == devicev1.ViaTokenPrefix+token.Name || token.Spec.Device == d.Name
}

// presentedToken returns the token when its ID exists and its secret matches, else nil.
func (w *work) presentedToken(ctx context.Context, p Proof) (*devicev1.DeviceToken, error) {
	if err := w.loadTokens(ctx); err != nil {
		return nil, err
	}
	var found *devicev1.DeviceToken
	stored := ""
	for _, t := range w.tokens {
		if t.Name == p.ID {
			found, stored = t, t.Spec.SHA256
		}
	}
	if !same(p.SHA256, stored) {
		return nil, nil
	}
	return found, nil
}

// repeat answers a request that was already carried out with the present state.
func (w *work) repeat(ctx context.Context, c *EnrollCommand, d *devicev1.Device, cred *devicev1.DeviceCredential) (AgentResult, error) {
	switch key := barred(d, cred, w.now); key {
	case "":
	case deviceproto.ErrKeyDevicePending:
		out := AgentResult{Status: http.StatusOK, Device: enrolled(d)}
		if d.Spec.Activation == nil {
			return out, nil
		}
		if c.Source.IsValid() && source(c.Source) != sourceOf(d) && w.openFrom(source(c.Source)) >= deviceproto.OpenBrowserPerSource {
			// The enrollment moves to this source and must not go past its limit there.
			return w.refuse(ctx, c, deviceproto.ErrKeyRateLimited, "too many open browser enrollments of this source")
		}
		// The server has only a digest of the old code and cannot show it again.
		d = d.DeepCopy()
		w.openActivation(d, c)
		if _, err := w.put(ctx, d); err != nil {
			return AgentResult{}, err
		}
		at := deviceproto.NewTime(d.Spec.Activation.ExpiresAt.Time)
		out.CodeExpiresAt = &at
		return out, nil
	default:
		return refusal(key), nil
	}
	cfg, err := w.s.config(ctx, w.tx, w.cfg, d, c.Format, due(w.cfg, cred, w.now, 0))
	if err != nil {
		return AgentResult{}, err
	}
	return AgentResult{Status: http.StatusOK, Device: enrolled(d), Config: cfg}, nil
}

// openActivation gives a browser enrollment the code of this request.
func (w *work) openActivation(d *devicev1.Device, c *EnrollCommand) {
	d.Spec.Activation = &devicev1.DeviceActivation{
		CodeSHA256: c.CodeSHA256,
		ExpiresAt:  metav1.NewTime(w.now.Add(deviceproto.ActivationSeconds * time.Second)),
	}
	if w.address != "" {
		annotate(d, sourceAnnotation, w.address)
	}
}

// create is steps 6 to 8 for a new device.
func (w *work) create(ctx context.Context, c *EnrollCommand, token *devicev1.DeviceToken, charged bool) (AgentResult, error) {
	facts, id := c.Request.Device, c.Request.Credential.ID
	d := &devicev1.Device{
		ObjectMeta: metav1.ObjectMeta{Name: id},
		Spec: devicev1.DeviceSpec{
			DisplayName: cut(facts.Hostname, devicev1.MaxDisplayName),
			State:       devicev1.StateActive,
			Kind:        devicev1.DeviceKindAgent,
			Platform:    string(facts.Platform),
			MachineHash: facts.Machine,
			Credentials: []devicev1.DeviceCredential{w.newCredential(c.Request.Credential)},
			EnrolledAt:  metav1.NewTime(w.now),
		},
	}
	var old []*devicev1.Device
	if token == nil {
		d.Spec.State, d.Spec.EnrolledVia, d.Spec.Group = devicev1.StatePending, devicev1.ViaBrowser, w.cfg.Devices.EnrollmentGroup()
		w.openActivation(d, c)
	} else {
		d.Spec.EnrolledVia, d.Spec.Group, d.Spec.Owner = devicev1.ViaTokenPrefix+token.Name, token.Spec.Group, token.Spec.Owner
		switch {
		case token.Spec.RequireApproval:
			d.Spec.State = devicev1.StatePending
			if token.Spec.ReplaceSameMachine {
				annotate(d, replaceAnnotation, "true")
			}
		case token.Spec.ReplaceSameMachine:
			old = w.sameMachine(facts.Machine, string(facts.Platform), id)
		}
	}

	if !w.room(d, old) {
		return w.refuse(ctx, c, deviceproto.ErrKeyRateLimited, "too many devices wait or are stored")
	}
	// A pending device takes no seat; the license has to cover devices all the same.
	counted := 0
	if d.Counts() {
		counted = w.counted(old)
	}
	if err := w.s.opts.License.CheckNew(ctx, w.tx, counted); isLicense(err) {
		return w.refuse(ctx, c, deviceproto.ErrKeyLicenseRequired, err.Error())
	} else if err != nil {
		return AgentResult{}, fmt.Errorf("devices: check the license: %w", err)
	}
	if len(old) > 0 {
		d.Spec.Name = old[0].Spec.Name
	} else {
		d.Spec.Name = w.name(slug(facts.Hostname), "")
	}

	out := AgentResult{Status: http.StatusCreated, Device: enrolled(d)}
	if d.Spec.Activation != nil {
		at := deviceproto.NewTime(d.Spec.Activation.ExpiresAt.Time)
		out.CodeExpiresAt = &at
	}
	if d.Spec.State == devicev1.StateActive {
		cfg, err := w.s.config(ctx, w.tx, w.cfg, d, c.Format, false)
		if err != nil {
			return AgentResult{}, err
		}
		out.Config = cfg
	}

	if err := w.sweep(ctx, d.Spec.Name, id); err != nil {
		return AgentResult{}, err
	}
	if err := w.charge(ctx, token, id, charged); err != nil {
		return AgentResult{}, err
	}
	if err := w.replaceDevices(ctx, old, id); err != nil {
		return AgentResult{}, err
	}
	stored, err := w.put(ctx, d)
	if err != nil {
		return AgentResult{}, err
	}
	return out, w.record(ctx, "device.enroll", nil, stored, "")
}

// enrollAgain gives an existing device a new credential, with a token made for it. The
// device keeps its ID, name, group, owner and state and takes no seat.
func (w *work) enrollAgain(ctx context.Context, c *EnrollCommand, token *devicev1.DeviceToken, charged bool) (AgentResult, error) {
	before := w.device(token.Spec.Device)
	switch {
	case before == nil || before.Spec.Kind != devicev1.DeviceKindAgent || !editable(before):
		return w.refuse(ctx, c, deviceproto.ErrKeyTokenInvalid, "the device of this link does not exist any more")
	case before.Spec.State == devicev1.StateDisabled:
		return w.refuse(ctx, c, deviceproto.ErrKeyDeviceDisabled, "")
	}
	d := before.DeepCopy()
	var gone []string
	for _, old := range d.Spec.Credentials {
		gone = append(gone, old.ID)
	}
	d.Spec.Credentials = []devicev1.DeviceCredential{w.newCredential(c.Request.Credential)}
	d.Spec.Platform, d.Spec.MachineHash = string(c.Request.Device.Platform), c.Request.Device.Machine

	out := AgentResult{Status: http.StatusOK, Device: enrolled(d)}
	if d.Spec.State == devicev1.StateActive {
		cfg, err := w.s.config(ctx, w.tx, w.cfg, d, c.Format, false)
		if err != nil {
			return AgentResult{}, err
		}
		out.Config = cfg
	}
	if err := w.sweep(ctx, "", c.Request.Credential.ID); err != nil {
		return AgentResult{}, err
	}
	if err := w.charge(ctx, token, c.Request.Credential.ID, charged); err != nil {
		return AgentResult{}, err
	}
	if err := w.release(ctx, gone...); err != nil {
		return AgentResult{}, err
	}
	stored, err := w.put(ctx, d)
	if err != nil {
		return AgentResult{}, err
	}
	return out, w.record(ctx, "device.enroll", before, stored, "enrolled again with a link for this device")
}

// charge takes one use of the token, unless this request took it before it broke off.
func (w *work) charge(ctx context.Context, token *devicev1.DeviceToken, id string, charged bool) error {
	if token == nil || charged {
		return nil
	}
	token = token.DeepCopy()
	token.Spec.Uses++
	token.Spec.LastDevice = id
	_, err := w.putToken(ctx, token)
	return err
}

// replaceDevices removes the old records of a machine that got a new one.
func (w *work) replaceDevices(ctx context.Context, old []*devicev1.Device, by string) error {
	for _, d := range old {
		if err := w.remove(ctx, d); err != nil {
			return err
		}
		if err := w.record(ctx, "device.replace", d, nil, "the same machine enrolled again as "+by); err != nil {
			return err
		}
	}
	return nil
}

// room checks the limits of 4.1 and of 5.9 for a new device. A browser enrollment whose
// code expired counts for none of them.
func (w *work) room(d *devicev1.Device, old []*devicev1.Device) bool {
	var total, pending, browser int
	for _, o := range w.devices {
		if o.Lapsed(w.now) || slices.Contains(old, o) {
			continue
		}
		total++
		if o.Spec.State != devicev1.StatePending {
			continue
		}
		pending++
		if o.Spec.EnrolledVia == devicev1.ViaBrowser {
			browser++
		}
	}
	switch {
	case total >= devicev1.MaxDevices:
		return false
	case d.Spec.State != devicev1.StatePending:
		return true
	case pending >= devicev1.MaxPending:
		return false
	}
	return d.Spec.EnrolledVia != devicev1.ViaBrowser || browser < devicev1.MaxPendingBrowser && w.openFrom(sourceOf(d)) < deviceproto.OpenBrowserPerSource
}

// openFrom counts the browser enrollments of a source whose code nobody has confirmed.
func (w *work) openFrom(from string) int {
	n := 0
	for _, d := range w.devices {
		if d.Spec.State == devicev1.StatePending && d.Spec.Activation != nil && !d.Lapsed(w.now) && sourceOf(d) == from {
			n++
		}
	}
	return n
}

// refuse answers with an error and leaves a trace for the administrator: always in the
// log, and in the audit trail once per source and hour (8.4), because anybody on the
// Internet can cause one. detail is never part of the answer.
func (w *work) refuse(ctx context.Context, c *EnrollCommand, key deviceproto.ErrorKey, detail string) (AgentResult, error) {
	reason := string(key)
	if detail != "" {
		reason += ": " + detail
	}
	w.s.opts.Logger.InfoContext(ctx, "device enrollment refused", "reason", reason, "source", w.address, "by", w.actor.String())
	out := refusal(key)
	if key == deviceproto.ErrKeyRateLimited {
		out.RetryAfter = deviceproto.EnrollLimitRetryAfter
	}
	from := source(c.Source)
	missed, first := w.s.refused.first(from, w.now)
	if !first {
		return out, nil
	}
	if missed > 0 {
		reason += fmt.Sprintf(" (%d more refused enrollments of this source since the last event)", missed)
	}
	w.changed = true
	err := w.tx.RecordAudit(ctx, audit.Event{
		Actor: w.actor, Action: "device.enroll-refused", Result: audit.ResultDenied, Reason: reason,
		Resource: audit.Resource{Kind: devicev1.KindDevice, Name: c.Request.Credential.ID},
		Request:  audit.Request{IP: w.address},
	})
	if err != nil {
		w.s.refused.forget(from)
		return AgentResult{}, fmt.Errorf("devices: record a refused enrollment: %w", err)
	}
	return out, nil
}

func (w *work) newCredential(c deviceproto.NewCredential) devicev1.DeviceCredential {
	return devicev1.DeviceCredential{ID: c.ID, Form: devicev1.FormHeader, SHA256: c.SHA256, CreatedAt: metav1.NewTime(w.now)}
}

// barred is the error of a device or credential that may not be used now, or empty.
// Like the policy index it looks at the expiry of the credential first.
func barred(d *devicev1.Device, c *devicev1.DeviceCredential, now time.Time) deviceproto.ErrorKey {
	switch {
	case c.ExpiresAt != nil && !now.Before(c.ExpiresAt.Time):
		return deviceproto.ErrKeyDeviceExpired
	case d.Spec.State == devicev1.StateActive:
		return ""
	case d.Spec.State == devicev1.StatePending:
		return deviceproto.ErrKeyDevicePending
	}
	return deviceproto.ErrKeyDeviceDisabled
}

func enrolled(d *devicev1.Device) *deviceproto.EnrolledDevice {
	state := deviceproto.StateActive
	if d.Spec.State == devicev1.StatePending {
		state = deviceproto.StatePending
	}
	return &deviceproto.EnrolledDevice{ID: d.Name, Name: d.Spec.Name, DisplayName: d.Spec.DisplayName, State: state}
}

func annotate(o metav1.Object, key, value string) {
	a := map[string]string{}
	for k, v := range o.GetAnnotations() {
		a[k] = v
	}
	if a[key] = value; value == "" {
		delete(a, key)
	}
	o.SetAnnotations(a)
}

// sourceOf is the limit key of the address that started a browser enrollment.
func sourceOf(d *devicev1.Device) string {
	addr, _ := netip.ParseAddr(d.Annotations[sourceAnnotation])
	return source(addr)
}
