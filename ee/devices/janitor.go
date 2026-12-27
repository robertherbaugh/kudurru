package devices

import (
	"context"
	"errors"
	"slices"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/audit"
)

const (
	// JanitorEvery is how often the leader runs Janitor.
	JanitorEvery = time.Hour
	// keepExpiredTokens is how long an administrator still sees an expired token.
	keepExpiredTokens = 7 * 24 * time.Hour
)

// Janitor removes in one background command the tokens that expired more than 7 days
// ago, browser enrollments whose code expired, and credentials after the overlap of
// their rotation (4.2). It reads first and commits nothing when there is nothing to
// remove. Nothing depends on it: all of these are already without effect.
//
// ctx has to allow reading through Options.Reader and Settings outside of a request.
func (s *Service) Janitor(ctx context.Context) error {
	devices, err := readDevices(ctx, s.opts.Reader)
	if err != nil {
		return err
	}
	tokens, err := readTokens(ctx, s.opts.Reader)
	if err != nil {
		return err
	}
	now := s.now()
	if !slices.ContainsFunc(tokens, func(t *devicev1.DeviceToken) bool { return stale(t, now) }) &&
		!slices.ContainsFunc(devices, func(d *devicev1.Device) bool { return editable(d) && (d.Lapsed(now) || len(ended(d, now)) > 0) }) {
		return nil
	}
	err = s.opts.Runner.Run(ctx, Command{Background: true}, func(ctx context.Context, tx Tx) error {
		w, err := s.begin(ctx, tx)
		if err != nil {
			return err
		}
		w.actor = audit.Actor{Kind: "system", ID: "devices-janitor"}
		if err := errors.Join(w.loadDevices(ctx), w.loadTokens(ctx)); err != nil {
			return err
		}
		if err := w.clean(ctx); err != nil {
			return err
		}
		if !w.changed {
			return ErrUnchanged
		}
		return nil
	})
	if errors.Is(err, ErrUnchanged) {
		return nil
	}
	return err
}

func (w *work) clean(ctx context.Context) error {
	for _, d := range w.devices {
		if !editable(d) {
			continue
		}
		if d.Lapsed(w.now) {
			if err := w.remove(ctx, d); err != nil {
				return err
			}
			continue
		}
		gone := ended(d, w.now)
		if len(gone) == 0 {
			continue
		}
		if err := w.release(ctx, gone...); err != nil {
			return err
		}
		d = d.DeepCopy()
		d.Spec.Credentials = slices.DeleteFunc(d.Spec.Credentials, func(c devicev1.DeviceCredential) bool { return slices.Contains(gone, c.ID) })
		if _, err := w.put(ctx, d); err != nil {
			return err
		}
	}
	for _, t := range w.tokens {
		if stale(t, w.now) {
			if err := w.removeToken(ctx, t); err != nil {
				return err
			}
		}
	}
	return nil
}

func stale(t *devicev1.DeviceToken, now time.Time) bool {
	return t.Spec.ExpiresAt != nil && now.Sub(t.Spec.ExpiresAt.Time) > keepExpiredTokens
}

// ended returns the credentials past their expiry. A device always keeps one: without
// any it would be an invalid record and vanish from every list.
func ended(d *devicev1.Device, now time.Time) []string {
	var out []string
	for _, c := range d.Spec.Credentials {
		if c.ExpiresAt != nil && !now.Before(c.ExpiresAt.Time) {
			out = append(out, c.ID)
		}
	}
	if len(out) == len(d.Spec.Credentials) {
		return nil
	}
	return out
}
