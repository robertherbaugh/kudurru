package engine

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const (
	statusSpacing = deviceproto.StatusSpacingSeconds * time.Second
	statusRetry   = time.Minute
)

// statusLoop reports to the server (5.9.4): after every change that was shown, and
// every statusSeconds while programs use DNS. An idle laptop sends nothing.
func (a *Agent) statusLoop(ctx context.Context) {
	var sent time.Time // the last attempt
	rest := statusSpacing
	for {
		a.mu.Lock()
		every := time.Duration(deviceproto.DefaultStatusSeconds) * time.Second
		if a.cfg != nil {
			every = time.Duration(a.cfg.StatusSeconds) * time.Second
		}
		due := a.statusDue
		a.mu.Unlock()
		at := sent.Add(every)
		if due {
			at = sent.Add(rest)
		}
		t := time.NewTimer(max(0, time.Until(at)))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.statusWake:
			t.Stop()
			continue
		case <-t.C:
		}
		if !due && !a.stub.LastQuery().After(sent) {
			sent = time.Now() // nobody used DNS: look again after another interval
			continue
		}
		report, up, targets, ok := a.report()
		if !ok {
			// Nothing can be sent now; a connection wakes this loop.
			select {
			case <-ctx.Done():
				return
			case <-a.statusWake:
			}
			continue
		}
		sent, rest = time.Now(), statusSpacing
		if err := a.send(ctx, report, up, targets); err != nil {
			a.log.Info("the status could not be reported", "error", err)
			rest = statusRetry
			if e := (*apiError)(nil); errors.As(err, &e) {
				rest = max(rest, e.retryAfter)
			}
			a.mu.Lock()
			a.statusDue = true
			a.mu.Unlock()
		}
	}
}

// report makes the body. ok is false when there is nothing to say or nobody to say it to.
func (a *Agent) report() (s *deviceproto.Status, up *conn, targets []target, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, reported := protection(a.shown.state)
	if !reported || a.up == nil || a.id == nil || a.revoked() {
		return nil, nil, nil, false
	}
	s = &deviceproto.Status{
		AgentVersion: printable(a.opts.Version), OSVersion: printable(a.facts.OSVersion), Protection: p, Reason: a.shown.reason,
		Since: deviceproto.NewTime(a.since), Strict: a.shown.strict, Endpoint: a.shown.endpoint, Endpoints: []deviceproto.EndpointStatus{},
		Gaps: append([]deviceproto.Gap{}, a.mem.Gaps...), Tamper: append([]deviceproto.Tamper{}, a.mem.Tamper...),
	}
	// The present endpoints, or the server would take the success of an address that they
	// replaced for theirs.
	for _, t := range a.attempts {
		if !t.previous && len(s.Endpoints) < deviceproto.MaxEndpoints {
			s.Endpoints = append(s.Endpoints, deviceproto.EndpointStatus{
				ID: t.ID, OK: t.err == nil, Reason: endpointReason(t.err), CheckedAt: deviceproto.NewTime(t.at),
			})
		}
	}
	a.statusDue = false
	return s, a.up, inOrder(a.targets(), a.up.target.ID), true
}

func (a *Agent) send(ctx context.Context, s *deviceproto.Status, up *conn, targets []target) error {
	err := a.anyEndpoint(ctx, up, targets, func(ctx context.Context, c *conn) error {
		_, err := c.formatted(ctx, apiRequest{
			method: http.MethodPost, path: deviceproto.PathStatus, secret: a.secretOf(up.target.instance), body: s,
		}, up.target.instance)
		return err
	})
	e := (*apiError)(nil)
	never := errors.As(err, &e) && (e.status == http.StatusBadRequest || e.status == http.StatusRequestEntityTooLarge)
	if err != nil && !never {
		return err
	}
	// Accepted, or never acceptable: each entry is reported once.
	a.change(func() {
		a.mem.Gaps = slices.DeleteFunc(a.mem.Gaps, func(g deviceproto.Gap) bool { return slices.Contains(s.Gaps, g) })
		a.mem.Tamper = slices.DeleteFunc(a.mem.Tamper, func(t deviceproto.Tamper) bool { return slices.Contains(s.Tamper, t) })
		a.save()
	})
	return nil
}

func (a *Agent) secretOf(instance string) string { return a.dial.credential(instance) }
