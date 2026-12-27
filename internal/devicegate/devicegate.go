// Package devicegate admits or refuses the queries of managed devices
// (dev-docs/device-agent.md 5.8 and 6.3). The control stage asks it for every query
// that came with a credential, after the check for malformed queries and instead of
// control.allowedNetworks.
//
// It never imports internal/license or ee/: an enrolled device is served without a
// license.
package devicegate

import (
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

// Fixed limits (6.3).
const (
	// FailuresPerMinute is how many refused credentials one source may show in a
	// minute, IPv4 per address and IPv6 per /64. Beyond it its refused queries are
	// dropped. A valid credential from the same source is never affected.
	FailuresPerMinute = 30
	// MaxEntries bounds each of the two tables; the oldest entry makes room.
	MaxEntries = 65536
)

// Options configures a Gate. The clock of both limits is the receive time of the
// request (pipeline.Request.Received).
type Options struct {
	// QPS and Burst are the first limits per device (SetLimits); 0 in QPS turns the
	// limit off.
	QPS, Burst int
}

// Gate counts the queries of devices and the refused credentials of sources. It is
// safe for concurrent use. Keep one Gate for the life of the process: its counts
// survive a change of the settings and of the policy.
type Gate struct {
	limits   atomic.Pointer[limits]
	devices  *table[string, bucket]
	failures *table[netip.Prefix, window]
	metrics  *metrics
}

// limits is the token bucket of every device.
type limits struct{ rate, burst float64 }

// bucket holds the tokens a device has left.
type bucket struct {
	tokens float64
	last   time.Time // of the last refill
}

// window counts the refused credentials of a source in the minute from start.
type window struct {
	start time.Time
	count int
}

// New returns a gate.
func New(o Options) *Gate {
	g := &Gate{devices: newTable[string, bucket](MaxEntries), failures: newTable[netip.Prefix, window](MaxEntries), metrics: newMetrics()}
	g.SetLimits(o.QPS, o.Burst)
	return g
}

// SetLimits changes the limit per device to the settings devices.rateLimit.qps and
// burst, without a restart. A burst below qps counts as qps.
func (g *Gate) SetLimits(qps, burst int) {
	qps = max(qps, 0)
	g.limits.Store(&limits{rate: float64(qps), burst: float64(max(burst, qps))})
}

// Action is what to do with a query.
type Action uint8

// The values of Action.
const (
	// Allow lets the query pass; control.allowedNetworks is not consulted. The other
	// rules of the control stage (blocked query types) still apply.
	Allow Action = iota
	// Refuse answers the query with Verdict.Refusal.
	Refuse
	// Drop gives no answer (pipeline.ErrDrop).
	Drop
)

// Verdict is the decision for one query.
type Verdict struct {
	Action Action
	// Refusal is set with Refuse. Its RCODE, its Extended DNS Error code and its text
	// are part of the protocol: Refusal.Answer and string(Refusal).
	Refusal deviceproto.Refusal
}

// Check decides about req, whose Client.Device is not nil and was looked at by the
// identify stage.
//
//   - A verified device passes. The first Check of a request (pipeline.Device.Charged)
//     takes one token of the bucket of the device ID; an empty bucket refuses this
//     one query with deviceproto.RefusalRateLimited. exempt is true for a client
//     group without a rate limit (policy.Membership.RateLimitExempt) and skips it.
//   - pipeline.DeviceUnavailable, and a device that was not checked, is refused with
//     deviceproto.RefusalUnavailable and not counted as a failure.
//   - Every other denial is refused with the text of the same name and counted
//     against the source address, once per request; beyond FailuresPerMinute the
//     verdict is Drop.
//
// Two devices behind one address do not share a bucket.
func (g *Gate) Check(req *pipeline.Request, exempt bool) Verdict {
	d := req.Client.Device
	first := !d.Charged
	if first {
		// Copies of the request share d: written once, before one exists.
		d.Charged = true
	}
	now := req.Received
	if now.IsZero() {
		now = time.Now()
	}
	if d.Verified() {
		if first {
			g.metrics.auth[pipeline.DeviceAllowed].Inc()
			if !exempt && !g.take(d.Identity.ID, now) {
				g.metrics.limited.Inc()
				return Verdict{Action: Refuse, Refusal: deviceproto.RefusalRateLimited}
			}
		}
		return Verdict{Action: Allow}
	}
	denied := d.Denied
	if !d.Checked || denied == pipeline.DeviceAllowed || int(denied) >= len(g.metrics.auth) {
		denied = pipeline.DeviceUnavailable
	}
	if first {
		g.metrics.auth[denied].Inc()
	}
	if denied == pipeline.DeviceUnavailable {
		return Verdict{Action: Refuse, Refusal: deviceproto.RefusalUnavailable}
	}
	if first && g.failed(req.Client.Addr.Addr(), now) > FailuresPerMinute {
		return Verdict{Action: Drop}
	}
	return Verdict{Action: Refuse, Refusal: refusals[denied]}
}

// refusals is the refusal table of dev-docs/device-agent.md 5.8.
var refusals = map[pipeline.DeviceDenial]deviceproto.Refusal{
	pipeline.DeviceUnknown:  deviceproto.RefusalUnknown,
	pipeline.DeviceDisabled: deviceproto.RefusalDisabled,
	pipeline.DevicePending:  deviceproto.RefusalPending,
	pipeline.DeviceExpired:  deviceproto.RefusalExpired,
}

// take refills the bucket of a device and takes one token.
func (g *Gate) take(device string, now time.Time) (ok bool) {
	l := g.limits.Load()
	if l.rate <= 0 {
		return true
	}
	g.devices.update(device, func(b *bucket, isNew bool) {
		if isNew {
			b.tokens, b.last = l.burst, now
		}
		// Requests of one device overtake one another, so now can lie before last.
		if elapsed := now.Sub(b.last); elapsed > 0 {
			b.tokens, b.last = b.tokens+elapsed.Seconds()*l.rate, now
		}
		b.tokens = min(b.tokens, l.burst)
		if ok = b.tokens >= 1; ok {
			b.tokens--
		}
	})
	return ok
}

// failed counts one refused credential and returns the count of its source in the
// running minute.
func (g *Gate) failed(a netip.Addr, now time.Time) (count int) {
	g.failures.update(source(a), func(w *window, isNew bool) {
		if isNew || now.Sub(w.start) >= time.Minute {
			*w = window{start: now}
		}
		w.count++
		count = w.count
	})
	return count
}

// source is what shares one failure limit: an IPv4 address, or an IPv6 /64, which one
// client can use completely. A query without an address has the zero Prefix.
func source(a netip.Addr) netip.Prefix {
	a = a.Unmap()
	bits := 32
	if a.Is6() {
		bits = 64
	}
	p, _ := a.WithZone("").Prefix(bits)
	return p
}
