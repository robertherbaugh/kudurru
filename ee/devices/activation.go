package devices

import (
	"context"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// try counts one attempt with an activation code. Lookup and confirmation share the
// limit, because both tell a right code from a wrong one.
func (s *Service) try(code string, by api.DeviceCaller) (digest string, err error) {
	if retry, ok := s.tries.take(by.Key, s.now()); !ok {
		return "", api.DeviceError(http.StatusTooManyRequests, api.KeyRateLimited, "too many tries", "", retry)
	}
	plain, ok := deviceproto.ParseActivationCode(code)
	if !ok {
		return "", wrongCode()
	}
	return deviceproto.ActivationDigest(plain), nil
}

func wrongCode() error {
	return api.DeviceError(http.StatusNotFound, api.KeyNotFound, "this code is wrong or has expired", "the agent shows a new code when the enrollment is started again", 0)
}

// browserOn refuses a right code while browser enrollment is off. An administrator who turns it off
// because somebody sends codes around does not have to wait until those have expired.
func browserOn(cfg *config.Config) error {
	if cfg.Devices.Enabled && cfg.Devices.Enrollment.Browser {
		return nil
	}
	return conflict("browser enrollment is off", "ask an administrator for an enrollment link")
}

// waiting returns the browser enrollment with this code.
func (s *Service) waiting(devices []*devicev1.Device, digest string) *devicev1.Device {
	for _, d := range devices {
		if a := d.Spec.Activation; a != nil && same(digest, a.CodeSHA256) && !d.Lapsed(s.now()) {
			return d
		}
	}
	return nil
}

// LookupDeviceActivation implements api.Devices.
func (s *Service) LookupDeviceActivation(ctx context.Context, code string, by api.DeviceCaller) (*api.DeviceActivation, error) {
	digest, err := s.try(code, by)
	if err != nil {
		return nil, err
	}
	cfg, err := s.opts.Settings(ctx)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	devices, err := readDevices(ctx, s.opts.Reader)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	d := s.waiting(devices, digest)
	if d == nil {
		return nil, wrongCode()
	}
	if err := browserOn(cfg); err != nil {
		return nil, err
	}
	return &api.DeviceActivation{
		Hostname: d.Spec.DisplayName, Platform: d.Spec.Platform, Address: d.Annotations[sourceAnnotation],
		CreatedAt: d.Spec.EnrolledAt.UTC(), ExpiresAt: d.Spec.Activation.ExpiresAt.UTC(),
	}, nil
}

// licensed hides the numbers of the license from a person who only adds his own laptop.
// An administrator's 402 names them (10.3); for him they are in the log.
func (s *Service) licensed(ctx context.Context, by api.DeviceCaller, err error) error {
	if by.Approver || !isLicense(err) {
		return err
	}
	s.opts.Logger.InfoContext(ctx, "device activation refused", "reason", err.Error(), "by", by.Key)
	return api.DeviceError(http.StatusPaymentRequired, api.KeyLicense, deviceproto.LicenseMessage, "", 0)
}

// ActivateDevice implements api.Devices.
func (s *Service) ActivateDevice(ctx context.Context, code string, by api.DeviceCaller) (*api.DeviceInfo, error) {
	digest, err := s.try(code, by)
	if err != nil {
		return nil, err
	}
	cfg, err := s.opts.Settings(ctx)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	// An approver confirms and approves in one step. That uses a second permission, which
	// the runner checks again.
	verbs, approver := []string{verbOwn}, cfg.Devices.Enrollment.RequireApproval && by.Approver
	if approver {
		verbs = append(verbs, verbApprove)
	}
	var out *devicev1.Device
	err = s.change(ctx, verbs, func(ctx context.Context, w *work) error {
		before := s.waiting(w.devices, digest)
		if before == nil {
			return wrongCode()
		}
		if err := browserOn(w.cfg); err != nil {
			return err
		}
		d := before.DeepCopy()
		d.Spec.Owner = principal(by)
		var err error
		if w.cfg.Devices.Enrollment.RequireApproval && !approver {
			// It takes no seat yet, but the license has to cover devices.
			if err := s.licensed(ctx, by, s.opts.License.CheckNew(ctx, w.tx, 0)); err != nil {
				return err
			}
			d.Spec.Activation = nil
			annotate(d, sourceAnnotation, "")
			out, err = w.put(ctx, d)
		} else {
			if err := s.licensed(ctx, by, s.opts.License.CheckNew(ctx, w.tx, w.counted(nil))); err != nil {
				return err
			}
			if approver {
				at := metav1.NewTime(w.now)
				d.Spec.ApprovedBy, d.Spec.ApprovedAt = d.Spec.Owner, &at
			}
			out, err = w.activate(ctx, d, nil)
		}
		if err != nil {
			return err
		}
		return w.record(ctx, "device.activate", before, out, "")
	})
	if err != nil {
		return nil, err
	}
	return s.describe(ctx, out), nil
}
