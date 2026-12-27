package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/pin"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The times of a race (11.5).
const (
	endpointSpacing  = 150 * time.Millisecond
	addressSpacing   = 100 * time.Millisecond
	addressTimeout   = 1500 * time.Millisecond // in a race that a query waits for
	patientTimeout   = 6 * time.Second         // in one that nobody waits for: a satellite needs 3 s
	loserTimeout     = 3 * time.Second
	addressesAtMost  = 4
	rememberedAtMost = 1 // while the name can be resolved
)

// dialer opens proven connections. It knows the present network through its functions.
type dialer struct {
	os      platform.OS
	forward *stub.Forwarder
	roots   *x509.CertPool // nil: the system's
	network func() (links []platform.Link, nat64 netip.Prefix)
	// remembered are addresses that worked for a host; good and bad change them.
	remembered func(host string) []netip.Addr
	good, bad  func(host string, addr netip.Addr)
	credential func(instance string) string
	// life ends with the agent: a race that goes on without its caller ends then too.
	life context.Context //nolint:containedctx // the time of the dialer, not of a call

	mu       sync.Mutex
	sessions map[string]tls.ClientSessionCache // by trust and URL
}

// checkFunc decides whether a proven connection is usable.
type checkFunc func(ctx context.Context, c *conn) error

// race connects to the targets in their order, 150 ms apart or as soon as the earlier
// ones failed, and returns the first one that passes check. each is the time of one
// address; the next address and the next endpoint never wait for it, so a fast one wins at
// once beside a slow one. With finish the losers go on for 3 seconds, or for the time of a
// patient race, so that report learns about each of them: that is the honest answer to
// "can this server be reached from here". report also learns what one address said while
// others of the same endpoint still have time. It may be called after race returned; work
// waits for those calls.
func (d *dialer) race(ctx context.Context, targets []target, urlOf func(target) string, check checkFunc, each time.Duration, finish bool, report func(target, error), work *sync.WaitGroup) (*conn, error) {
	if len(targets) == 0 {
		return nil, errNoEndpoint
	}
	type result struct {
		n   int // in targets
		t   target
		c   *conn
		err error
	}
	own, cancel := context.WithCancel(ctx)
	if finish {
		cancel()
		losers := loserTimeout
		if each > addressTimeout {
			losers = raceLongest
		}
		own, cancel = context.WithTimeout(d.life, losers)
	}
	results := make(chan result, len(targets))
	started := 0
	waiting := map[int]target{}
	start := func() {
		n, t := started, targets[started]
		started++
		waiting[n] = t
		go func() {
			c, err := d.endpoint(own, t, urlOf(t), check, each, func(err error) { report(t, err) })
			results <- result{n, t, c, err}
		}()
	}
	start()
	running, errs := 1, []error(nil)
	timer := time.NewTimer(endpointSpacing)
	defer timer.Stop()
	for running > 0 {
		select {
		case <-ctx.Done():
			cancel()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				for _, t := range waiting {
					report(t, ctx.Err())
				}
			}
			work.Go(func() {
				for range running {
					if r := <-results; r.c != nil {
						r.c.Close()
					}
				}
			})
			return nil, errors.Join(append(errs, ctx.Err())...)
		case <-timer.C:
			if started < len(targets) {
				start()
				running++
				timer.Reset(endpointSpacing)
			}
		case r := <-results:
			running--
			delete(waiting, r.n)
			report(r.t, r.err)
			if r.err != nil {
				errs = append(errs, r.err)
				if running == 0 && started < len(targets) {
					start()
					running++
					timer.Reset(endpointSpacing)
				}
				continue
			}
			for finish && started < len(targets) {
				start()
				running++
			}
			if !finish {
				cancel()
			}
			work.Go(func() {
				defer cancel()
				for range running {
					l := <-results
					if l.c != nil {
						l.c.Close()
					}
					if finish {
						report(l.t, l.err)
					}
				}
			})
			return r.c, nil
		}
	}
	cancel()
	return nil, errors.Join(errs...)
}

// candidate is one address of a host.
type candidate struct {
	addr       netip.Addr
	remembered bool
}

// endpoint connects to one URL of an endpoint: up to 4 addresses, 100 ms apart. failed
// learns of an address that failed while there is still hope for another one.
func (d *dialer) endpoint(ctx context.Context, t target, rawURL string, check checkFunc, each time.Duration, failed func(error)) (*conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	port := uint64(443)
	if p := u.Port(); p != "" {
		if port, err = strconv.ParseUint(p, 10, 16); err != nil {
			return nil, err
		}
	}
	host := u.Hostname()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	queue, fresh := d.addresses(ctx, t, host)
	type result struct {
		candidate
		c   *conn
		err error
	}
	results := make(chan result, addressesAtMost)
	started, running, rememberedStarted := map[netip.Addr]bool{}, 0, 0
	var last error
	var spacing <-chan time.Time
	for {
		// Start the next address when its time has come.
		for spacing == nil && len(queue) > 0 && len(started) < addressesAtMost {
			next := queue[0]
			queue = queue[1:]
			if started[next.addr] || next.remembered && fresh != nil && rememberedStarted >= rememberedAtMost {
				continue
			}
			started[next.addr] = true
			running++
			if next.remembered {
				rememberedStarted++
			}
			go func() {
				c, err := d.connect(ctx, t, host, netip.AddrPortFrom(next.addr, uint16(port)), check, each) //nolint:gosec // G115: parsed with 16 bits
				results <- result{next, c, err}
			}()
			spacing = time.After(addressSpacing)
		}
		if running == 0 && fresh == nil && (len(queue) == 0 || len(started) >= addressesAtMost) {
			if last == nil {
				last = errResolve
			}
			return nil, last
		}
		select {
		case <-spacing:
			spacing = nil
		case more, ok := <-fresh:
			if !ok {
				fresh = nil
				continue
			}
			queue = mix(queue, more)
			if len(more) == 0 { // the name cannot be resolved here
				for _, a := range d.remembered(host) {
					queue = append(queue, candidate{addr: a, remembered: true})
				}
			}
		case r := <-results:
			running--
			if r.err == nil {
				if running > 0 {
					cancel()
					go func() {
						for range running {
							if l := <-results; l.c != nil {
								l.c.Close()
							}
						}
					}()
				}
				return r.c, nil
			}
			// What a remembered address says tells little: it may be a stranger's by now.
			// One that this network has no way to tells nothing.
			if last == nil || platform.NoRoute(last) || !r.remembered && !platform.NoRoute(r.err) {
				last = r.err
			}
			if running == 0 {
				spacing = nil
			} else if !r.remembered && !platform.NoRoute(r.err) && ctx.Err() == nil {
				failed(r.err)
			}
		case <-ctx.Done():
			go func() {
				for range running {
					if l := <-results; l.c != nil {
						l.c.Close()
					}
				}
			}()
			if last == nil {
				last = ctx.Err()
			}
			return nil, last
		}
	}
}

// addresses returns what can be tried at once and a channel with what the network's
// resolvers say. The channel gives an empty list when they know nothing, and is closed
// afterwards; it is nil for a host that is an address.
func (d *dialer) addresses(ctx context.Context, t target, host string) (now []candidate, fresh <-chan []netip.Addr) {
	links, _ := d.network()
	for _, s := range t.Addresses {
		if a, err := netip.ParseAddr(s); err == nil {
			now = append(now, candidate{addr: a.Unmap()})
		}
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return []candidate{{addr: a.Unmap()}}, nil
	}
	if old := d.remembered(host); len(old) > 0 {
		now = append(now, candidate{addr: old[0], remembered: true})
	}
	// The agent is the system's resolver and must not ask itself, so it asks the
	// resolvers of the default links and of the VPNs directly. A forged answer leads to
	// a machine that fails the trust check.
	var ask []platform.Link
	for _, l := range links {
		if len(l.Resolvers) > 0 && (l.Default || l.Kind == platform.LinkVPN) {
			ask = append(ask, l)
		}
	}
	if len(ask) == 0 {
		p := stub.Plan{Links: links}
		if l, ok := p.DefaultLink(); ok {
			ask = append(ask, l)
		}
	}
	ch := make(chan []netip.Addr, len(ask)+1)
	go func() {
		defer close(ch)
		var wg sync.WaitGroup
		var mu sync.Mutex
		found := false
		for _, l := range ask {
			wg.Go(func() {
				addrs, err := d.forward.Addresses(ctx, l, host)
				if err != nil || len(addrs) == 0 {
					return
				}
				mu.Lock()
				found = true
				mu.Unlock()
				ch <- addrs
			})
		}
		wg.Wait()
		if !found {
			ch <- nil
		}
	}()
	return now, ch
}

// translate returns the address under which a network with IPv6 only reaches an IPv4
// address.
func (d *dialer) translate(addr netip.Addr) netip.Addr {
	if _, nat64 := d.network(); addr.Is4() && nat64.IsValid() {
		return stub.Embed(nat64, addr)
	}
	return addr
}

// mix puts fresh addresses in front, IPv6 and IPv4 in turn.
func mix(queue []candidate, more []netip.Addr) []candidate {
	var six, four, out []candidate
	for _, a := range more {
		if a = a.Unmap(); a.Is4() {
			four = append(four, candidate{addr: a})
		} else {
			six = append(six, candidate{addr: a})
		}
	}
	for i := range max(len(six), len(four)) {
		if i < len(six) {
			out = append(out, six[i])
		}
		if i < len(four) {
			out = append(out, four[i])
		}
	}
	return append(out, queue...)
}

// connect goes all the way to one address, TCP, trust and check, within the given time.
func (d *dialer) connect(ctx context.Context, t target, host string, at netip.AddrPort, check checkFunc, limit time.Duration) (*conn, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	handshake := func(ctx context.Context) (*tls.Conn, error) {
		raw, err := d.os.Dial(ctx, 0, "tcp", netip.AddrPortFrom(d.translate(at.Addr()), at.Port()))
		if err != nil {
			return nil, err
		}
		tc := tls.Client(raw, d.trust(t, host))
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, err
		}
		return tc, nil
	}
	tc, err := handshake(ctx)
	if err != nil {
		if r := endpointReason(err); r == deviceproto.EndpointPinMismatch || r == deviceproto.EndpointBadCertificate {
			d.bad(host, at.Addr())
		}
		return nil, err
	}
	c := newConn(t, at, tc, handshake)
	c.credential = func() string { return d.credential(t.instance) }
	if err := check(ctx, c); err != nil {
		c.Close()
		return nil, err
	}
	if _, err := netip.ParseAddr(host); err != nil {
		d.good(host, at.Addr())
	}
	return c, nil
}

// trust is the rule of the endpoint. The session cache belongs to one rule and URL, so
// that a session never crosses from one to the other; the rule runs again on a resumed
// session all the same.
func (d *dialer) trust(t target, host string) *tls.Config {
	var c *tls.Config
	if t.Trust == deviceproto.TrustPin {
		c = pin.Pinned(host, t.pins)
	} else {
		c = pin.WebPKI(host, d.roots)
	}
	key := string(t.Trust) + " " + t.DNS + " " + host
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sessions == nil {
		d.sessions = map[string]tls.ClientSessionCache{}
	}
	if d.sessions[key] == nil {
		d.sessions[key] = tls.NewLRUClientSessionCache(4)
	}
	c.ClientSessionCache = d.sessions[key]
	return c
}

// inOrder puts the endpoint that won last on this network first.
func inOrder(targets []target, winner string) []target {
	out := slices.Clone(targets)
	slices.SortStableFunc(out, func(a, b target) int {
		switch {
		case a.ID == winner && b.ID != winner:
			return -1
		case b.ID == winner && a.ID != winner:
			return 1
		}
		return 0
	})
	return out
}
