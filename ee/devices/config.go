package devices

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// errNoConfig means that this server has nothing an agent could use: no endpoint, or
// a pin endpoint without a pin. The agent gets 503 unavailable (5.9.3).
var errNoConfig = errors.New("devices: no config for an agent")

// instance is Options.Instance with the error that its contract promises: 503, for an
// administrator and for an agent, which then asks again.
func (s *Service) instance(ctx context.Context) (string, error) {
	instance, err := s.opts.Instance(ctx)
	if err != nil {
		s.opts.Logger.WarnContext(ctx, "the identity of this server is not known yet", "error", err)
		return "", api.DeviceError(http.StatusServiceUnavailable, api.KeyUnavailable, "the store is not ready yet", "", 5*time.Second)
	}
	return instance, nil
}

// config projects the config of one device (dev-docs/device-agent.md 5.9.3). Two nodes
// with the same settings, key and objects write the same bytes: nothing here is random
// or depends on the node or the time, except rotate, which the tag does not cover.
func (s *Service) config(ctx context.Context, from objects, cfg *config.Config, d *devicev1.Device, format int, rotate bool) (*deviceproto.Config, error) {
	instance, err := s.instance(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := s.settingsOf(ctx, from, d.Spec.Group)
	if err != nil {
		return nil, err
	}
	pins := append([]string{}, s.opts.Pins()...)
	endpoints, logging := cfg.DeviceEndpoints(), cfg.DeviceLogging()
	policy, notice := devicev1.AgentPolicy(settings)
	if policy.Protected {
		policy.RemovalCodeHash = deviceproto.RemovalCodeHash(s.removalKey, d.Name)
	}
	seed := deviceproto.Seed(deviceproto.SeedInput{Instance: instance, Endpoints: endpoints, Pins: pins, Logging: logging})
	logging.Notice = notice
	c := &deviceproto.Config{
		Format: format, Protocol: deviceproto.FormatMax, Instance: instance,
		Tag:       devicev1.ConfigTag(seed, settings, d),
		Device:    deviceproto.ConfigDevice{ID: d.Name, Name: d.Spec.Name, DisplayName: strings.ToValidUTF8(d.Spec.DisplayName, "\ufffd")},
		Endpoints: endpoints, Pins: pins, Policy: policy, Logging: logging,
		RefreshSeconds: deviceproto.DefaultRefreshSeconds, StatusSeconds: deviceproto.DefaultStatusSeconds,
		Rotate: rotate,
	}
	// An agent drops a config with one bad value. Better to say here that it is bad.
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", errNoConfig, err)
	}
	return c, nil
}

// due reports whether a credential has to be replaced. early is how much sooner a
// rotation is accepted than asked for (5.9.5). Only the credential in use rotates, not
// one that was replaced already.
func due(cfg *config.Config, c *devicev1.DeviceCredential, now time.Time, early time.Duration) bool {
	age := cfg.Devices.CredentialMaxAge.Std()
	return age > 0 && c.ExpiresAt == nil && now.Sub(c.CreatedAt.Time) >= age-early
}

// protected reports whether the group of a device asks for the removal code.
func (s *Service) protected(ctx context.Context, from objects, d *devicev1.Device) (bool, error) {
	settings, err := s.settingsOf(ctx, from, d.Spec.Group)
	return settings != nil && settings.Protected, err
}

// hasPublic reports whether a device can reach this server from outside.
func hasPublic(endpoints []deviceproto.Endpoint) bool {
	return slices.ContainsFunc(endpoints, func(e deviceproto.Endpoint) bool { return e.Scope == deviceproto.ScopePublic })
}
