package engine

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/pin"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Times and limits of 11.6.
const (
	portalAgain   = 5 * time.Second
	portalEvery   = 5 * time.Minute
	portalTimeout = 3 * time.Second
	portalBytes   = 64 << 10
	portalWindows = 3 // of a closed group, per network and day
	trustEvery    = 15 * time.Minute
	nat64Again    = 5 * time.Second // and then twice as long each time
)

// connectivity is the check of an operating system for a sign-in page. The addresses are
// those that the system itself asks, so the agent's request tells nobody anything new.
type connectivity struct {
	url     string
	genuine func(body string) bool
}

func connectivityOf(goos string) connectivity {
	switch goos {
	case "windows":
		return connectivity{"http://www.msftconnecttest.com/connecttest.txt", func(b string) bool { return strings.TrimSpace(b) == "Microsoft Connect Test" }}
	case "darwin":
		return connectivity{"http://captive.apple.com/hotspot-detect.html", func(b string) bool { return strings.Contains(b, "Success") }}
	default:
		return connectivity{"http://nmcheck.gnome.org/check_network_status.txt", func(b string) bool { return strings.HasPrefix(b, "NetworkManager is online") }}
	}
}

// portalLoop looks for a sign-in page while the server cannot be reached: once per
// network, then every 5 minutes, and every 5 seconds while there is one, so that
// protection returns soon after the sign-in.
func (a *Agent) portalLoop(ctx context.Context) {
	for {
		a.mu.Lock()
		seen, again := a.portal, time.Until(a.portalAt.Add(portalAgain))
		a.mu.Unlock()
		var timer <-chan time.Time
		t := time.NewTimer(clamp(again, time.Second, portalAgain))
		if seen {
			timer = t.C
		}
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.portalWake:
			t.Stop()
		case <-timer:
		}
		a.lookForPortal(ctx)
	}
}

func (a *Agent) lookForPortal(ctx context.Context) {
	now := time.Now()
	a.mu.Lock()
	link, ok := (&stub.Plan{Links: a.network.Links}).DefaultLink()
	epoch := a.epoch
	due := a.portal && now.Sub(a.portalAt) >= portalAgain || a.portalEpoch != epoch+1 || now.Sub(a.portalAt) >= portalEvery
	if a.up != nil || !a.raced || a.id == nil || a.revoked() || !ok || !link.Default || !due {
		a.mu.Unlock()
		return
	}
	a.portalEpoch, a.portalAt = epoch+1, now // 0 is "never"
	a.mu.Unlock()

	found, date, err := a.connectivity(ctx, link)
	if err != nil {
		return // neither a page nor the Internet: that says nothing
	}
	passed := false
	a.change(func() {
		if a.epoch != epoch || a.up != nil {
			return
		}
		if !date.IsZero() {
			a.skew = time.Until(date)
		}
		passed = a.portal && !found
		if found && !a.portal {
			a.log.Info("this network wants a sign-in")
			a.portal = true
			if a.closed() {
				a.openPortal(time.Now())
			}
		}
		if !found {
			a.portal, a.portalUntil = false, time.Time{}
		}
	})
	if passed {
		a.health.Kick()
	}
}

// openPortal lets a closed group use the network's DNS for the sign-in page: for
// portalBypass and at most 3 times per network in 24 hours, because a hostile network
// can fake the page. Agent.mu is held.
func (a *Agent) openPortal(now time.Time) bool {
	window := time.Duration(a.cfg.Policy.PortalBypassSeconds) * time.Second
	if window == 0 || a.mem.PortalWindows(a.network.ID, now) >= portalWindows {
		return false
	}
	a.mem.OpenPortal(a.network.ID, now)
	a.portalUntil = now.Add(window)
	a.save()
	return true
}

// connectivity fetches the address of the check. It follows no redirect, runs nothing and
// keeps no text; found is true for every answer that is not the genuine one.
func (a *Agent) connectivity(ctx context.Context, link platform.Link) (found bool, date time.Time, err error) {
	ctx, cancel := context.WithTimeout(ctx, portalTimeout)
	defer cancel()
	check := connectivityOf(a.opts.GOOS)
	u, err := url.Parse(check.url)
	if err != nil {
		return false, time.Time{}, err
	}
	addrs, err := a.stub.Forwarder().Addresses(ctx, link, u.Hostname())
	if err != nil {
		return false, time.Time{}, err
	}
	transport := &http.Transport{
		Proxy: nil, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: maxHeaderLen,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return a.dialAny(ctx, link.Index, addrs, 80) },
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, check.url, nil)
	if err != nil {
		return false, time.Time{}, err
	}
	req.Header.Set("User-Agent", agentName)
	resp, err := client.Do(req)
	if err != nil {
		return false, time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, portalBytes))
	if err != nil {
		return false, time.Time{}, err
	}
	if resp.StatusCode == http.StatusOK && check.genuine(string(body)) {
		return false, served(resp.Header), nil // a page's own clock says nothing
	}
	return true, time.Time{}, nil
}

// served is the time of the answer, or zero when it is not known. The checks of the
// systems come from caches (Apple's has days of Age): their Date is when the copy was
// made, and Age says how old the copy is (RFC 9111, 5.1).
func served(h http.Header) time.Time {
	date, err := http.ParseTime(h.Get("Date"))
	if err != nil {
		return time.Time{}
	}
	ages := h.Values("Age")
	if len(ages) == 0 {
		return date
	}
	age, err := strconv.ParseUint(strings.TrimSpace(ages[0]), 10, 31)
	if len(ages) > 1 || err != nil {
		return time.Time{}
	}
	return date.Add(time.Duration(age) * time.Second)
}

// dialAny opens the first address that answers.
func (a *Agent) dialAny(ctx context.Context, link int, addrs []netip.Addr, port uint16) (net.Conn, error) {
	last := errResolve
	for _, addr := range addrs[:min(len(addrs), addressesAtMost)] {
		one, cancel := context.WithTimeout(ctx, addressTimeout)
		c, err := a.os.Dial(one, link, "tcp", netip.AddrPortFrom(a.dial.translate(addr.Unmap()), port))
		cancel()
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// trustLoop learns what a network is: whether it translates IPv4 (NAT64), and whether it
// is one that the group trusts.
func (a *Agent) trustLoop(ctx context.Context) {
	learned, asked, again := -1, -1, nat64Again
	for {
		a.mu.Lock()
		epoch, links, networks := a.epoch, a.network.Links, []deviceproto.TrustedNetwork(nil)
		if a.cfg != nil && a.id != nil && !a.revoked() {
			networks = a.cfg.Policy.TrustedNetworks
		}
		due := len(networks) > 0 && !time.Now().Before(a.trustAt)
		a.mu.Unlock()

		next := time.Duration(trustEvery)
		if learned != epoch {
			if asked != epoch {
				asked, again = epoch, nat64Again
			}
			if a.learnNAT64(ctx, epoch, links) {
				learned = epoch
			} else {
				next, again = again, min(2*again, trustEvery)
			}
		}
		if due {
			name := a.provenNetwork(ctx, links, networks)
			a.change(func() {
				if a.epoch != epoch || ctx.Err() != nil {
					return
				}
				if name != "" && a.trusted == "" {
					a.log.Info("this network has proved that it is a trusted one")
				}
				a.trusted, a.trustAt = name, time.Now().Add(trustEvery)
			})
		} else if len(networks) == 0 {
			a.change(func() { a.trusted = "" })
		}
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.trustWake:
			t.Stop()
		case <-t.C:
		}
	}
}

// learnNAT64 finds the prefix of a network without IPv4 (RFC 7050): an IPv4 address with
// no route shows such a network without a packet. It returns false when the network could
// not say yet.
func (a *Agent) learnNAT64(ctx context.Context, epoch int, links []platform.Link) bool {
	link, ok := (&stub.Plan{Links: links}).DefaultLink()
	if !ok {
		return true
	}
	if c, err := a.os.Dial(ctx, 0, "udp4", netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 0, 170}), stubPort)); err == nil {
		_ = c.Close()
		return true
	}
	m, err := a.stub.Forwarder().Exchange(ctx, link, dns.Question{Name: stub.NAT64Name, Qtype: dns.TypeAAAA, Qclass: dns.ClassINET}, false)
	if err != nil || m.Rcode != dns.RcodeSuccess && m.Rcode != dns.RcodeNameError {
		return false
	}
	prefix, ok := stub.NAT64Prefix(m)
	if !ok {
		return true
	}
	a.log.Info("this network has IPv6 only and translates IPv4", "prefix", prefix.String())
	a.change(func() {
		if a.epoch == epoch {
			a.nat64 = prefix
		}
	})
	a.health.Kick() // addresses of the server can be IPv4
	return true
}

// provenNetwork returns the name of the first trusted network that proves itself with a
// TLS handshake: the host of its URL, resolved by the network itself, presents the key.
// The resolvers of a VPN do not count, or the VPN would make every hotel an office. No
// request is sent.
func (a *Agent) provenNetwork(ctx context.Context, links []platform.Link, networks []deviceproto.TrustedNetwork) string {
	var own []platform.Link
	for _, l := range links {
		if l.Kind != platform.LinkVPN {
			own = append(own, l)
		}
	}
	link, ok := (&stub.Plan{Links: own}).DefaultLink()
	if !ok {
		return ""
	}
	for _, n := range networks {
		if a.proves(ctx, link, n) {
			return n.Name
		}
	}
	return ""
}

func (a *Agent) proves(ctx context.Context, link platform.Link, n deviceproto.TrustedNetwork) bool {
	ctx, cancel := context.WithTimeout(ctx, portalTimeout)
	defer cancel()
	u, err := url.Parse(n.URL)
	if err != nil {
		return false
	}
	port := uint16(443)
	if p := u.Port(); p != "" {
		at, err := netip.ParseAddrPort("127.0.0.1:" + p)
		if err != nil {
			return false
		}
		port = at.Port()
	}
	host := u.Hostname()
	addrs := []netip.Addr{}
	if ip, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, ip)
	} else if addrs, err = a.stub.Forwarder().Addresses(ctx, link, host); err != nil {
		return false
	}
	c, err := a.dialAny(ctx, link.Index, addrs, port)
	if err != nil {
		return false
	}
	defer func() { _ = c.Close() }()
	return tls.Client(c, pin.Pinned(host, []string{n.SPKI})).HandshakeContext(ctx) == nil
}
