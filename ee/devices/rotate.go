package devices

import (
	"context"
	"net/http"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// presentedDevice returns the device and its credential when the ID exists as an agent
// credential and the secret matches, else nil.
func (w *work) presentedDevice(p Proof) (*devicev1.Device, *devicev1.DeviceCredential) {
	d, c := w.credential(p.ID)
	stored := ""
	if c != nil {
		stored = c.SHA256
	}
	if !same(p.SHA256, stored) || c.Form != devicev1.FormHeader {
		return nil, nil
	}
	w.actor = audit.Actor{Kind: actorDevice, ID: d.Name}
	return d, c
}

// rotate is POST /rotate (dev-docs/device-agent.md 5.9.5).
func (w *work) rotate(ctx context.Context, c *RotateCommand) (AgentResult, error) {
	before, used := w.presentedDevice(c.Credential)
	if before == nil {
		return refusal(deviceproto.ErrKeyDeviceUnknown), nil
	}
	if key := barred(before, used, w.now); key != "" {
		return refusal(key), nil
	}
	if c.Format < deviceproto.FormatMin || c.Format > deviceproto.FormatMax {
		return refusal(deviceproto.ErrKeyFormatUnsupported), nil
	}
	if !editable(before) {
		return refusal(deviceproto.ErrKeyReadOnly), nil
	}
	if have := credentialOf(before, c.New.ID); have != nil && same(c.New.SHA256, have.SHA256) {
		cfg, err := w.s.config(ctx, w.tx, w.cfg, before, c.Format, false)
		return AgentResult{Status: http.StatusOK, Config: cfg}, err
	}
	// A thief of a credential could otherwise move the device to a secret of his own
	// and cause a commit with every request.
	if !due(w.cfg, used, w.now, deviceproto.RotationToleranceSeconds*time.Second) {
		return refusal(deviceproto.ErrKeyRotationNotDue), nil
	}
	if w.taken(c.New.ID) {
		return refusal(deviceproto.ErrKeyCredentialConflict), nil
	}

	d := before.DeepCopy()
	end := metav1.NewTime(w.now.Add(deviceproto.RotationOverlapSeconds * time.Second))
	credentialOf(d, used.ID).ExpiresAt = &end
	d.Spec.Credentials = append(d.Spec.Credentials, w.newCredential(c.New))
	var gone []string
	for len(d.Spec.Credentials) > devicev1.MaxCredentials {
		oldest := oldestReplaced(d.Spec.Credentials)
		gone = append(gone, d.Spec.Credentials[oldest].ID)
		d.Spec.Credentials = slices.Delete(d.Spec.Credentials, oldest, oldest+1)
	}
	cfg, err := w.s.config(ctx, w.tx, w.cfg, d, c.Format, false)
	if err != nil {
		return AgentResult{}, err
	}
	if err := w.sweep(ctx, "", c.New.ID); err != nil {
		return AgentResult{}, err
	}
	if len(gone) > 0 {
		if err := w.release(ctx, gone...); err != nil {
			return AgentResult{}, err
		}
	}
	stored, err := w.put(ctx, d)
	if err != nil {
		return AgentResult{}, err
	}
	return AgentResult{Status: http.StatusOK, Config: cfg}, w.record(ctx, "device.rotate", before, stored, "")
}

// oldestReplaced is the position of the credential that a rotation replaced first.
func oldestReplaced(list []devicev1.DeviceCredential) int {
	oldest := 0
	for i := range list {
		if list[i].ExpiresAt != nil && (list[oldest].ExpiresAt == nil || list[i].ExpiresAt.Before(list[oldest].ExpiresAt)) {
			oldest = i
		}
	}
	return oldest
}

// leave is DELETE /device (5.9.6).
func (w *work) leave(ctx context.Context, c *LeaveCommand) (AgentResult, error) {
	d, used := w.presentedDevice(c.Credential)
	if d == nil {
		return refusal(deviceproto.ErrKeyDeviceUnknown), nil
	}
	if key := barred(d, used, w.now); key != "" && key != deviceproto.ErrKeyDevicePending {
		return refusal(key), nil
	}
	if !editable(d) {
		return refusal(deviceproto.ErrKeyReadOnly), nil
	}
	locked, err := w.s.protected(ctx, w.tx, d)
	if err != nil {
		return AgentResult{}, err
	}
	if locked {
		return refusal(deviceproto.ErrKeyDeviceProtected), nil
	}
	if err := w.remove(ctx, d); err != nil {
		return AgentResult{}, err
	}
	return AgentResult{Status: http.StatusNoContent}, w.record(ctx, "device.leave", d, nil, "")
}
