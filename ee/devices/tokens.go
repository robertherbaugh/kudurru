package devices

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// defaultTokenLife is how long a link works when the request does not say.
const defaultTokenLife = time.Hour

func describeToken(t *devicev1.DeviceToken) api.DeviceTokenInfo {
	out := api.DeviceTokenInfo{
		ID: t.Name, Description: t.Spec.Description, Group: t.Spec.Group, Owner: t.Spec.Owner, CreatedBy: t.Spec.CreatedBy,
		MaxUses: t.Spec.MaxUses, Uses: t.Spec.Uses, RequireApproval: t.Spec.RequireApproval,
		ReplaceSameMachine: t.Spec.ReplaceSameMachine, Device: t.Spec.Device,
	}
	if t.Spec.ExpiresAt != nil {
		end := t.Spec.ExpiresAt.UTC()
		out.ExpiresAt = &end
	}
	return out
}

// ListDeviceTokens implements api.Devices.
func (s *Service) ListDeviceTokens(ctx context.Context) ([]api.DeviceTokenInfo, error) {
	tokens, err := readTokens(ctx, s.opts.Reader)
	if err != nil {
		return nil, s.problem(ctx, err)
	}
	slices.SortFunc(tokens, func(a, b *devicev1.DeviceToken) int {
		return cmp.Or(b.CreationTimestamp.Compare(a.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})
	out := make([]api.DeviceTokenInfo, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, describeToken(t))
	}
	return out, nil
}

// CreateDeviceToken implements api.Devices.
func (s *Service) CreateDeviceToken(ctx context.Context, request api.DeviceTokenRequest, by api.DeviceCaller) (*api.DeviceTokenCreated, error) {
	life, err := tokenLife(request)
	if err != nil {
		return nil, err
	}
	var out *api.DeviceTokenCreated
	err = s.change(ctx, []string{verbEnroll}, func(ctx context.Context, w *work) error {
		endpoints, err := w.usable()
		if err != nil {
			return err
		}
		t, group, err := w.newToken(ctx, request)
		if err != nil {
			return err
		}
		t.Spec.CreatedBy = principal(by)
		if life > 0 {
			end := metav1.NewTime(w.now.Add(life))
			t.Spec.ExpiresAt = &end
		}
		wire, id := devicecred.NewToken()
		t.Name, t.Spec.SHA256 = id, devicecred.Hash(wire)

		bundle, err := s.bundle(ctx, endpoints)
		if err != nil {
			return err
		}
		bundle.Token = wire
		if t.Spec.ExpiresAt != nil {
			bundle.ExpiresAt = t.Spec.ExpiresAt.Unix()
		}
		settings, err := s.settingsOf(ctx, w.tx, group)
		if err != nil {
			return err
		}
		text, err := bundle.Encode()
		if err != nil {
			return conflict("devices.endpoints does not fit into an enrollment link", "check the addresses on the Settings page")
		}
		stored, err := w.putToken(ctx, t)
		if err != nil {
			return err
		}
		if err := w.record(ctx, "devicetoken.create", nil, stored, ""); err != nil {
			return err
		}
		out = &api.DeviceTokenCreated{
			DeviceTokenInfo: describeToken(stored), Secret: wire, Bundle: text, Link: deviceproto.Link(text),
			Commands: Commands(s.opts.Version, text), Warnings: awayWarnings(endpoints, closed(settings)),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// tokenLife reads expiresIn; 0 is a token without an end.
func tokenLife(r api.DeviceTokenRequest) (time.Duration, error) {
	switch {
	case r.ExpiresIn == nil:
		return defaultTokenLife, nil
	case *r.ExpiresIn == api.DeviceTokenNever && r.Device != "":
		return 0, invalid("expiresIn: a link for an existing device needs an end")
	case *r.ExpiresIn == api.DeviceTokenNever && r.MaxUses == nil:
		return 0, invalid("maxUses: required for a token that never expires")
	case *r.ExpiresIn == api.DeviceTokenNever:
		return 0, nil
	}
	life, err := time.ParseDuration(*r.ExpiresIn)
	if err != nil || life < time.Second {
		return 0, invalid("expiresIn: use a duration such as 1h, or never")
	}
	return life, nil
}

// usable returns the endpoints when a machine could be enrolled now.
func (w *work) usable() ([]deviceproto.Endpoint, error) {
	if !w.cfg.Devices.Enabled {
		return nil, conflict("managed devices are off", "set devices.enabled, or use Add a device on the Devices page")
	}
	endpoints := w.cfg.DeviceEndpoints()
	if len(endpoints) == 0 {
		return nil, conflict("devices.endpoints is empty, so a device would not find this server", "add the address of this server, or use Add a device on the Devices page")
	}
	return endpoints, nil
}

// newToken makes the token without its secret, expiry and creator, and returns the
// group its devices will be in.
func (w *work) newToken(ctx context.Context, r api.DeviceTokenRequest) (*devicev1.DeviceToken, string, error) {
	if err := w.loadTokens(ctx); err != nil {
		return nil, "", err
	}
	if len(w.tokens) >= devicev1.MaxTokens {
		return nil, "", conflict(fmt.Sprintf("there are %d enrollment tokens already", len(w.tokens)), "delete those that are not needed any more")
	}
	t := &devicev1.DeviceToken{Spec: devicev1.DeviceTokenSpec{Description: r.Description, MaxUses: 1}}
	if r.Device != "" {
		if r.Group != nil || r.Owner != nil || r.MaxUses != nil || r.RequireApproval != nil || r.ReplaceSameMachine != nil {
			return nil, "", invalid("device: group, owner, maxUses, requireApproval and replaceSameMachine must be absent; the device keeps what it has")
		}
		// A device that is enrolled again takes no seat: no license is asked.
		d, err := w.target(r.Device, "")
		switch {
		case err != nil:
			return nil, "", err
		case d.Spec.Kind != devicev1.DeviceKindAgent:
			return nil, "", conflict("this device uses a native profile and has no agent", "revoke it and create a new profile")
		case d.Spec.State == devicev1.StateDisabled:
			return nil, "", conflict("this device is disabled", "enable it first")
		case d.Spec.Activation != nil:
			return nil, "", conflict("nobody has confirmed the code of this device yet", "confirm the code, or revoke the device")
		}
		t.Spec.Device = d.Name
		return t, d.Spec.Group, nil
	}

	// The feature and the number of nodes, but not the free seats: a link for the
	// replacement of a laptop is useful with a full license.
	if err := w.s.opts.License.CheckNew(ctx, w.tx, 0); err != nil {
		return nil, "", err
	}
	t.Spec.Group = w.cfg.Devices.DefaultGroup
	if r.Group != nil {
		if err := w.checkGroup(ctx, *r.Group); err != nil {
			return nil, "", err
		}
		t.Spec.Group = *r.Group
	}
	if r.Owner != nil {
		t.Spec.Owner = *r.Owner
	}
	if r.MaxUses != nil {
		t.Spec.MaxUses = *r.MaxUses
	}
	t.Spec.RequireApproval = r.RequireApproval != nil && *r.RequireApproval
	t.Spec.ReplaceSameMachine = t.Spec.MaxUses == 1
	if r.ReplaceSameMachine != nil {
		t.Spec.ReplaceSameMachine = *r.ReplaceSameMachine
	}
	return t, t.Spec.Group, nil
}

// bundle is the content of an enrollment link without a secret.
func (s *Service) bundle(ctx context.Context, endpoints []deviceproto.Endpoint) (deviceproto.Bundle, error) {
	instance, err := s.instance(ctx)
	if err != nil {
		return deviceproto.Bundle{}, err
	}
	var pins []string
	if slices.ContainsFunc(endpoints, func(e deviceproto.Endpoint) bool { return e.Trust == deviceproto.TrustPin }) {
		pins = s.opts.Pins()
	}
	return deviceproto.NewBundle(instance, pins, endpoints), nil
}

// Commands are the lines of dev-docs/device-agent.md 8.1 that enroll a machine with the
// agent of a version, built from fixed text and the encoded bundle alone, which has no
// character that a shell treats specially inside single quotes. All but the last give the
// link to the standard input, because every user can read the arguments of a process and
// sudo writes them to the system log.
func Commands(version, bundle string) api.DeviceCommands {
	link := deviceproto.Link(bundle)
	return api.DeviceCommands{
		Linux:   "printf %s '" + link + "' | sudo kudurru-agent enroll -",
		MacOS:   "printf %s '" + link + "' | sudo '/Library/Kudurru Agent/kudurru-agent' enroll -",
		Windows: "'" + link + `' | & "$env:ProgramFiles\Kudurru Agent\kudurru-agent.exe" enroll -`,
		MSI:     "msiexec /i " + WindowsInstaller(version, "x64") + ` /qn ENROLL_LINK="` + bundle + `"`,
	}
}

// awayWarnings say what happens to a device away from home when no endpoint is public.
// closed is true for a group that answers no names without the server.
func awayWarnings(endpoints []deviceproto.Endpoint, closed bool) []api.DeviceWarning {
	switch {
	case hasPublic(endpoints):
		return []api.DeviceWarning{}
	case closed:
		return []api.DeviceWarning{{
			Key:     api.DeviceWarnClosedWithoutPublic,
			Message: "This group answers no names without the server, and no endpoint is public: away from home its devices have no DNS at all.",
		}}
	}
	return []api.DeviceWarning{{
		Key:     api.DeviceWarnNoPublicEndpoint,
		Message: "Away from home devices use the local network's DNS without filtering.",
	}}
}

// closed reports whether a group answers no names without the server.
func closed(settings *v1alpha1.DeviceSettings) bool {
	return settings != nil && settings.FailMode == v1alpha1.DeviceFailClosed
}

// DeleteDeviceToken implements api.Devices.
func (s *Service) DeleteDeviceToken(ctx context.Context, id string) error {
	return s.change(ctx, []string{verbEnroll}, func(ctx context.Context, w *work) error {
		if err := w.loadTokens(ctx); err != nil {
			return err
		}
		for _, t := range w.tokens {
			if t.Name == id {
				if err := w.removeToken(ctx, t); err != nil {
					return err
				}
				return w.record(ctx, "devicetoken.delete", t, nil, "")
			}
		}
		return notFound("enrollment token")
	})
}
