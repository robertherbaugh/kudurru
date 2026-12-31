package engine

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Times of GET /config (5.9.3).
const (
	configRetry  = time.Minute
	revokedRetry = time.Hour
	tagJitter    = 5 * time.Second
	tagSpacing   = 10 * time.Second
)

// jitter is a random time below d.
func jitter(d time.Duration) time.Duration {
	return rand.N(d) //nolint:gosec // G404: spreads load, guards nothing
}

// refreshEvery is refreshSeconds. Agent.mu is held.
func (a *Agent) refreshEvery() time.Duration {
	if a.cfg == nil {
		return configRetry
	}
	return time.Duration(a.cfg.RefreshSeconds) * time.Second
}

// wantConfig asks for the settings at a time, or earlier when that was planned already.
// Agent.mu is held.
func (a *Agent) wantConfig(at time.Time) {
	if a.configDue.IsZero() || at.Before(a.configDue) {
		a.configDue = at
		signal(a.configWake)
	}
}

// configLoop fetches the settings whenever they are due.
func (a *Agent) configLoop(ctx context.Context) {
	for {
		a.mu.Lock()
		due := a.configDue
		if a.id == nil {
			due = time.Time{}
		}
		a.mu.Unlock()
		var timer <-chan time.Time
		t := time.NewTimer(max(0, time.Until(due)))
		if !due.IsZero() {
			timer = t.C
		}
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.configWake:
			t.Stop()
			continue
		case <-timer:
		}
		a.mu.Lock()
		a.configDue = time.Time{}
		a.mu.Unlock()
		next := a.refresh(ctx)
		a.mu.Lock()
		a.wantConfig(time.Now().Add(next)) // unless another tag asked for less meanwhile
		a.mu.Unlock()
	}
}

// refresh asks for the settings, uses them, and rotates the credential when the server
// wants that. It returns when to ask again.
func (a *Agent) refresh(ctx context.Context) time.Duration {
	now := time.Now()
	a.mu.Lock()
	if a.id == nil {
		a.mu.Unlock()
		return configRetry
	}
	if a.revoked() && now.Sub(a.mem.RevokedAt) >= forgetAfter {
		a.log.Info("the server has not known this machine for 30 days; its enrollment is deleted")
		a.forget()
		a.mu.Unlock()
		return configRetry
	}
	a.configTry = now
	id, up, tag := *a.id, a.up, ""
	if a.cfg != nil && a.configErr == nil {
		tag = a.cfg.Tag
	}
	targets := inOrder(a.targets(), a.mem.Winner[a.network.ID].Endpoint)
	a.mu.Unlock()

	c, err := a.fetch(ctx, up, targets, id.Credential, id.Instance, tag)
	if (is(err, deviceproto.ErrKeyDeviceUnknown) || is(err, deviceproto.ErrKeyDeviceExpired)) && id.Next != "" {
		// The reply to a rotation was lost and the old credential is over by now.
		var other error
		if c, other = a.fetch(ctx, up, targets, id.Next, id.Instance, ""); other == nil {
			a.adopt(id.Next)
			id.Credential, id.Next, err = id.Next, "", nil
		}
	}
	if ctx.Err() != nil {
		return configRetry
	}
	if err != nil {
		return a.refused(err)
	}
	if c != nil {
		a.use(c, id.Instance)
	}
	rotate := c != nil && c.Rotate
	a.change(func() {
		a.configAt, a.configErr, a.configFailed = time.Now(), nil, false
		if a.revoked() {
			a.revive()
		}
	})
	if rotate || id.Next != "" {
		if err := a.rotate(ctx, up, targets, id.Instance); err != nil {
			a.log.Warn("the credential could not be changed; it is tried again", "error", err)
			return configRetry
		}
	}
	// The listener's settings can have changed too: does it still look at the credential?
	a.health.Verify()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prev != nil {
		a.health.Kick() // the new endpoints have not worked yet; perhaps they do now
	}
	return a.refreshEvery()
}

// fetch is GET /config with a credential. A nil config is the answer 304.
func (a *Agent) fetch(ctx context.Context, present *conn, targets []target, credential, instance, tag string) (*deviceproto.Config, error) {
	var out *deviceproto.Config
	err := a.anyEndpoint(ctx, present, targets, func(ctx context.Context, c *conn) error {
		r, err := c.formatted(ctx, apiRequest{method: http.MethodGet, path: deviceproto.PathConfig, secret: credential, etag: tag}, instance)
		switch {
		case err != nil:
			return err
		case r.status == http.StatusNotModified:
			return nil
		}
		out, err = readConfig(r.body, instance)
		return err
	})
	return out, err
}

// readConfig checks everything of 5.9.3 before the settings are used.
func readConfig(body []byte, instance string) (*deviceproto.Config, error) {
	c := new(deviceproto.Config)
	if err := deviceproto.DecodeStrict(body, c); err != nil {
		return nil, errReply
	}
	if c.Instance != instance {
		return nil, errWrongServer
	}
	return c, nil
}

// refused handles an error of GET /config and returns when to ask again.
func (a *Agent) refused(err error) time.Duration {
	now := time.Now()
	a.log.Warn("the settings could not be refreshed", "error", err)
	next, answered := configRetry, (*apiError)(nil)
	a.change(func() {
		a.configFailed = true
		switch {
		case is(err, deviceproto.ErrKeyDeviceUnknown):
			if a.revoked() {
				next = revokedRetry
			} else if a.unknown(now) {
				a.revoke(now)
				next = revokedRetry
			}
		case is(err, deviceproto.ErrKeyDevicePending):
			a.approval = a.up == nil
		case errors.Is(err, errAgentOld), errors.Is(err, errServerOld), errors.Is(err, errReply):
			a.configErr = err
			next = a.refreshEvery()
		case a.revoked():
			next = revokedRetry
		case errors.As(err, &answered):
			next = max(next, answered.retryAfter)
		case a.up == nil:
			next = a.refreshEvery() // or as soon as there is a connection
		}
	})
	switch e := (*apiError)(nil); {
	case a.isRevoked():
		a.health.Drop(errIdle)
	case errors.As(err, &e) && (e.status == http.StatusUnauthorized || e.status == http.StatusForbidden):
		a.health.Verify() // does it still answer DNS for this device?
	}
	return next
}

func (a *Agent) isRevoked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revoked()
}

// revoke believes the removal: DNS is released, and the credential stays for 30 days,
// because a server that was restored from a backup may learn the device again (5.8).
func (a *Agent) revoke(now time.Time) {
	a.log.Warn("the server has removed this machine; DNS is released")
	a.mem.RevokedAt, a.mem.PausedUntil = now, time.Time{}
	a.useUpManagedLink()
	a.up, a.portal, a.trusted = nil, false, ""
	a.save()
}

// revive ends a revocation. Agent.mu is held.
func (a *Agent) revive() {
	a.log.Info("the server knows this machine again")
	a.mem.RevokedAt, a.unknownSince = time.Time{}, time.Time{}
	a.reset(time.Now())
	a.save()
	a.health.Kick()
}

// reset starts over with the connection: queries wait for the first race. Agent.mu is
// held.
func (a *Agent) reset(now time.Time) {
	a.epoch++
	a.raced, a.trying, a.holdUntil, a.attempts, a.up, a.downErr = false, time.Time{}, now.Add(stub.HoldMax), nil, nil, nil
	a.portal, a.portalUntil, a.trusted, a.trustAt = false, time.Time{}, "", time.Time{}
	a.unknownSince, a.approval, a.configErr, a.configFailed = time.Time{}, false, nil, false
	signal(a.trustWake)
}

// forget deletes the enrollment. Agent.mu is held; the caller drops the connection.
func (a *Agent) forget() {
	a.logError("the enrollment cannot be deleted", a.store.SetIdentity(nil))
	a.setIdentity(nil)
	a.cfg, a.prev = nil, nil
	a.mem.RevokedAt, a.mem.PausedUntil, a.mem.Gaps, a.mem.Tamper = time.Time{}, time.Time{}, nil, nil
	a.mem.Winner, a.mem.LastGood = map[string]store.Winner{}, map[string][]store.GoodAddr{}
	a.reset(time.Now())
	a.save()
	a.evaluate(time.Now())
}

// use puts new settings in force. The endpoints before them stay in the race until a
// new one has worked, so that a typing error in the dashboard cuts nobody off.
func (a *Agent) use(c *deviceproto.Config, instance string) {
	a.change(func() {
		if a.id == nil || a.id.Instance != instance || c.Instance != instance {
			return
		}
		old := a.cfg
		moved := old != nil && (!slices.EqualFunc(old.Endpoints, c.Endpoints, sameEndpoint) || !slices.Equal(old.Pins, c.Pins))
		if moved && a.prev == nil {
			a.prev = old
		}
		a.cfg = c
		a.keepAttempts()
		a.logError("the settings cannot be written", a.store.SetConfig(a.cfg, a.prev))
		a.seenTag.Store(&c.Tag)
		if old == nil || old.Tag != c.Tag {
			a.log.Info("new settings", "tag", c.Tag, "endpoints", len(c.Endpoints))
			a.stub.FlushServer()
			a.trustAt = time.Time{}
			for _, w := range []chan struct{}{a.steerWake, a.trustWake, a.statusWake} {
				signal(w)
			}
		}
		if moved {
			a.health.Kick()
		}
	})
}

func sameEndpoint(a, b deviceproto.Endpoint) bool {
	return a.ID == b.ID && a.DNS == b.DNS && a.API == b.API && a.Trust == b.Trust && a.Scope == b.Scope && slices.Equal(a.Addresses, b.Addresses)
}

// rotate replaces the credential (5.9.5). The new one is on the disk before the server
// hears of it, and the old one stays until the reply, so a lost reply loses nothing:
// the same request is repeated.
func (a *Agent) rotate(ctx context.Context, present *conn, targets []target, instance string) error {
	for range 2 {
		a.mu.Lock()
		if a.id == nil || a.id.Instance != instance {
			a.mu.Unlock()
			return errIdle
		}
		if a.id.Next == "" {
			next := *a.id
			next.Next, _ = devicecred.Generate(devicecred.FormHeader)
			if err := a.store.SetIdentity(&next); err != nil {
				a.mu.Unlock()
				return err
			}
			a.id = &next
		}
		id := *a.id
		a.mu.Unlock()

		p, _ := devicecred.FromHeaderValue(id.Next)
		var c *deviceproto.Config
		err := a.anyEndpoint(ctx, present, targets, func(ctx context.Context, conn *conn) error {
			r, err := conn.formatted(ctx, apiRequest{
				method: http.MethodPost, path: deviceproto.PathRotate, secret: id.Credential,
				body: deviceproto.RotateRequest{Credential: deviceproto.NewCredential{ID: p.ID, SHA256: devicecred.Hash(id.Next)}},
			}, instance)
			if err != nil {
				return err
			}
			c, err = readConfig(r.body, instance)
			return err
		})
		conflict := is(err, deviceproto.ErrKeyCredentialConflict)
		switch {
		case err == nil:
			a.adopt(id.Next)
			a.use(c, instance)
			a.log.Info("the credential was changed")
			return nil
		case conflict, is(err, deviceproto.ErrKeyRotationNotDue), is(err, deviceproto.ErrKeyReadOnly):
			a.change(func() {
				if a.id != nil && a.id.Next == id.Next {
					a.id.Next = ""
					a.logError("the enrollment cannot be written", a.store.SetIdentity(a.id))
				}
			})
			if !conflict {
				return nil // the old one stays
			}
		default:
			return err
		}
	}
	return errors.New("the server refused two new credentials")
}

// adopt makes the next credential the present one.
func (a *Agent) adopt(credential string) {
	a.change(func() {
		if a.id == nil || a.id.Next != credential {
			return
		}
		id := *a.id
		id.Credential, id.Next = credential, ""
		a.logError("the enrollment cannot be written", a.store.SetIdentity(&id))
		a.setIdentity(&id)
	})
}
