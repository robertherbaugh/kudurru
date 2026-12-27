package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// errIdle: there is no server to connect to.
var errIdle = errors.New("this machine is not connected to a server")

// askServer is how the stub reaches the server.
func (a *Agent) askServer(ctx context.Context, wire []byte) (*dns.Msg, error) {
	r, err := a.health.Do(ctx, wire)
	if err != nil {
		if a.health.current() == nil {
			return nil, stub.ErrDown
		}
		return nil, err
	}
	if r.Tag != "" && r.Tag != *a.seenTag.Load() {
		a.sawTag(r.Tag)
	}
	return r.Msg, nil
}

// sawTag notices that the server has other settings for this device. Cached answers
// follow the old ones, so they go at once.
func (a *Agent) sawTag(tag string) {
	a.seenTag.Store(&tag)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil || a.cfg.Tag == tag {
		return
	}
	a.stub.FlushServer()
	now := time.Now()
	// Not a whole fleet in the same second, and no storm when two nodes disagree.
	at := now.Add(jitter(tagJitter))
	if soonest := a.configTry.Add(tagSpacing); at.Before(soonest) {
		at = soonest
	}
	a.wantConfig(at)
}

// raceServer is the Dialer of the breaker.
func (a *Agent) raceServer(ctx context.Context, patient bool) (Conn, error) {
	a.mu.Lock()
	if a.id == nil || a.revoked() {
		a.mu.Unlock()
		return nil, errIdle
	}
	// The first race on a network goes on to the end, for the status report, and so does
	// one with new endpoints, or the old ones would win for ever.
	epoch, finish := a.epoch, a.fullRace != a.epoch || a.prev != nil
	a.fullRace = epoch
	targets := inOrder(a.targets(), a.mem.Winner[a.network.ID].Endpoint)
	a.mu.Unlock()

	each, ended := addressTimeout, false // Agent.mu guards ended
	if patient {
		each = patientTimeout
		late := time.AfterFunc(raceMost, func() {
			a.change(func() {
				if !ended && a.epoch == epoch {
					a.late()
				}
			})
		})
		defer late.Stop()
	}

	report := func(t target, err error) {
		again := false
		a.change(func() {
			if a.epoch != epoch || a.id == nil || a.id.Instance != t.instance {
				return
			}
			now, known := a.current(t)
			if !known {
				return
			}
			a.attemptOf(now, err)
			if err == nil && !now.previous && a.prev != nil {
				a.confirmed()
				if a.up != nil {
					_, stays := a.current(a.up.target)
					again = !stays
				}
			}
		})
		if again {
			a.health.Kick() // over to the new endpoints
		}
	}
	c, err := a.dial.race(ctx, targets, func(t target) string { return t.DNS }, func(ctx context.Context, c *conn) error { return c.firstProbe(ctx) }, each, finish, report, &a.work)
	a.mu.Lock()
	ended = true
	moved, gone := a.epoch != epoch, a.id == nil || a.revoked() || len(targets) > 0 && a.id.Instance != targets[0].instance
	a.mu.Unlock()
	switch {
	case gone:
		if c != nil {
			c.Close()
		}
		return nil, errIdle
	case err != nil && moved:
		return nil, errors.Join(errMoved, err) // it says nothing about the new network
	case err != nil:
		return nil, err
	}
	return c, nil
}

// confirmed ends the time of the previous settings: a present endpoint has worked.
func (a *Agent) confirmed() {
	a.prev = nil
	a.keepAttempts()
	a.logError("the settings cannot be written", a.store.SetConfig(a.cfg, nil))
}

// healthChanged gets each new connection, and nil with the reason after a failed race.
func (a *Agent) healthChanged(c Conn, err error) {
	won, _ := c.(*conn)
	now := time.Now()
	a.change(func() {
		if won == nil {
			a.lost(err, now)
			return
		}
		if a.id == nil || a.id.Instance != won.target.instance {
			return // raceServer and Drop settle this
		}
		a.raced, a.trying, a.up, a.downErr = true, time.Time{}, won, nil
		a.unknownSince, a.approval = time.Time{}, false
		a.portal, a.portalUntil = false, time.Time{}
		a.mem.Won(a.network.ID, won.target.ID, now)
		switch now, known := a.current(won.target); {
		case !known:
			a.health.Kick() // the settings changed twice during the race
		case !now.previous && a.prev != nil:
			a.confirmed()
		}
		if !a.id.Proven {
			a.id.Proven = true
			a.logError("the enrollment cannot be written", a.store.SetIdentity(a.id))
			signal(a.steerWake)
		}
		a.save()
		if a.cfg == nil || now.Sub(a.configAt) >= a.refreshEvery() || a.configFailed {
			a.wantConfig(now)
		}
		a.log.Info("connected to the server", "endpoint", won.target.ID, "url", won.target.DNS, "address", won.addr.String())
	})
	signal(a.statusWake)
}

// late is called when the first race on a network has taken as long as anybody waits for
// one. The fail mode decides from here on, and a sign-in page is looked for, as after a
// failed race. The race may still be won over a slow line, so people read "cannot be
// reached" only 3 seconds later. Agent.mu is held.
func (a *Agent) late() {
	if a.raced || a.up != nil {
		return
	}
	a.raced, a.trying = true, time.Now().Add(settle)
	signal(a.portalWake)
}

// lost draws the conclusions from a failed race.
func (a *Agent) lost(err error, now time.Time) {
	if a.up != nil {
		a.log.Info("the connection to the server is lost", "error", err)
	}
	a.up, a.downErr = nil, err
	if errors.Is(err, errIdle) || errors.Is(err, errMoved) {
		return
	}
	a.raced, a.trying = true, time.Time{}
	unknown, other, pending := 0, 0, false
	for _, t := range a.attempts {
		d := (*Denied)(nil)
		switch {
		case errors.As(t.err, &d) && d.Refusal == deviceproto.RefusalUnknown:
			unknown++
		case d != nil:
			other++
			pending = pending || d.Refusal == deviceproto.RefusalPending
		case t.err == nil, errors.Is(t.err, errDraining):
			other++
		}
	}
	a.approval = pending
	switch {
	case other > 0:
		a.unknownSince = time.Time{}
	case unknown > 0 && a.unknownSince.IsZero():
		a.unknownSince = now
	}
	if a.unknown(now) || a.id != nil && a.id.Next != "" && unknown+other > 0 {
		a.wantConfig(now)
	}
	signal(a.portalWake)
}

// unknown reports whether every endpoint that was reached has said for 5 minutes that
// it does not know the device (5.8). GET /config has the last word.
func (a *Agent) unknown(now time.Time) bool {
	return !a.unknownSince.IsZero() && now.Sub(a.unknownSince) >= unknownFor
}

// raceDelay is the time until the next race in the background: 1, 2, 4 … 30 s. After ten
// failures it is 5 minutes where the server is not expected: it refuses this device, or
// it can only be reached at home and this is another network.
func (a *Agent) raceDelay(failures int, err error) time.Duration {
	if errors.Is(err, errIdle) {
		return -1
	}
	d := min(time.Second<<clamp(time.Duration(failures-1), 0, 5), retryMax)
	if failures <= 10 {
		return d
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	denied := (*Denied)(nil)
	_, home := a.mem.Winner[a.network.ID]
	away := !home && !slices.ContainsFunc(a.targets(), func(t target) bool { return t.Scope != deviceproto.ScopeLAN })
	if away || errors.As(err, &denied) && denied.Refusal != deviceproto.RefusalUnavailable {
		if left := unknownFor - time.Since(a.unknownSince); !a.unknownSince.IsZero() && left > 0 {
			return min(loneRetry, max(left, time.Second)) // the end of the wait before a removal is believed
		}
		return loneRetry
	}
	return d
}
