package engine

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/pin"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Denied is the refusal of the device by a server that was reached (5.8).
type Denied struct{ Refusal deviceproto.Refusal }

// Error implements error.
func (d *Denied) Error() string { return "the server refused this device: " + string(d.Refusal) }

// The other outcomes of an attempt.
var (
	errDraining    = errors.New("the server is shutting down")
	errIgnored     = errors.New("the server did not look at the credential")
	errWrongServer = errors.New("another server answered")
	errResolve     = errors.New("the name of the server has no address here")
	errGone        = errors.New("the connection is closed")
	errNoEndpoint  = errors.New("there is no endpoint to try")
)

// statusError is an HTTP answer that no kudurru gives to this request.
type statusError struct{ status int }

func (e *statusError) Error() string { return fmt.Sprintf("unexpected HTTP status %d", e.status) }

// endpointReason is the word for the status report (5.11).
func endpointReason(err error) deviceproto.EndpointReason {
	var (
		denied  *Denied
		cert    *tls.CertificateVerificationError
		timeout net.Error
		op      *net.OpError
	)
	switch {
	case err == nil:
		return deviceproto.EndpointOK
	case errors.As(err, &denied) && denied.Refusal == deviceproto.RefusalUnavailable, errors.Is(err, errDraining):
		return deviceproto.EndpointUnavailable
	case denied != nil:
		return deviceproto.EndpointDenied
	case errors.Is(err, errIgnored):
		return deviceproto.EndpointCredentialIgnored
	case errors.Is(err, errWrongServer):
		return deviceproto.EndpointWrongServer
	case errors.Is(err, errResolve):
		return deviceproto.EndpointResolveFailed
	case errors.Is(err, pin.ErrMismatch):
		return deviceproto.EndpointPinMismatch
	case errors.As(err, &cert):
		return deviceproto.EndpointBadCertificate
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return deviceproto.EndpointTimeout
	case platform.Refused(err):
		return deviceproto.EndpointRefused
	case errors.As(err, &op) && op.Op == "dial":
		return deviceproto.EndpointTimeout // nothing came back
	default:
		return deviceproto.EndpointHTTPError
	}
}

// wrongDate reports whether a certificate was refused only because of its dates, and
// whether it is not valid yet, which a right clock hardly ever sees.
func wrongDate(err error) (dates, early bool) {
	var invalid x509.CertificateInvalidError
	if !errors.As(err, &invalid) || invalid.Reason != x509.Expired || invalid.Cert == nil {
		return false, false
	}
	return true, time.Now().Before(invalid.Cert.NotBefore)
}

// target is one endpoint with the pins that belong to it.
type target struct {
	deviceproto.Endpoint
	instance string // of the server that the endpoint belongs to
	pins     []string
	// previous marks an endpoint of the settings before the present ones; it stays in
	// the race until a new one has worked once (5.9.3).
	previous bool
}

// sameAs reports whether both lead to the same place with the same trust. The name of an
// endpoint does not matter.
func (t target) sameAs(o target) bool {
	return o.instance == t.instance && o.DNS == t.DNS && o.API == t.API && o.Trust == t.Trust &&
		slices.Equal(o.Addresses, t.Addresses) && slices.Equal(o.pins, t.pins)
}

// conn is one HTTP connection to one origin of an endpoint, over which the server has
// proved itself. With HTTP/2 it is exactly one TCP connection: a new one is a new conn
// with a new probe. An HTTP/1.1 proxy gets up to 8 with the same address and rule.
type conn struct {
	target     target
	addr       netip.AddrPort
	transport  *http.Transport
	client     *http.Client
	credential func() string // the device credential, read for each query

	mu     sync.Mutex
	open   []net.Conn
	first  net.Conn
	closed bool

	rtt  time.Duration
	node string // from the health name
}

const (
	idleTimeout  = 4 * time.Minute // before the server's 5, so that the agent closes
	maxHTTP1     = 8
	maxDNSReply  = 65535
	mediaDNS     = "application/dns-message"
	mediaJSON    = "application/json"
	agentName    = "kudurru-agent"
	maxHeaderLen = 16 << 10
)

// newConn wraps a TLS connection whose handshake is done. again opens another one for
// HTTP/1.1.
func newConn(t target, addr netip.AddrPort, first *tls.Conn, again func(context.Context) (*tls.Conn, error)) *conn {
	c := &conn{target: t, addr: addr, first: first, open: []net.Conn{first}}
	h2 := first.ConnectionState().NegotiatedProtocol == "h2"
	c.transport = &http.Transport{
		Proxy: nil, ForceAttemptHTTP2: true, DisableCompression: true, MaxResponseHeaderBytes: maxHeaderLen,
		IdleConnTimeout: idleTimeout, MaxConnsPerHost: maxHTTP1, MaxIdleConnsPerHost: maxHTTP1,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c.mu.Lock()
			next, closed := c.first, c.closed
			c.first = nil
			c.mu.Unlock()
			switch {
			case closed:
				return nil, errGone
			case next != nil:
				return next, nil
			case h2:
				return nil, errGone
			}
			more, err := again(ctx)
			if err != nil {
				return nil, err
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.closed {
				_ = more.Close()
				return nil, errGone
			}
			c.open = append(c.open, more)
			return more, nil
		},
	}
	c.client = &http.Client{Transport: c.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c
}

// Close implements Conn.
func (c *conn) Close() {
	c.mu.Lock()
	open := c.open
	c.open, c.first, c.closed = nil, nil, true
	c.mu.Unlock()
	c.transport.CloseIdleConnections()
	for _, n := range open {
		// Not the TLS connection: its goodbye could wait for a network that is gone.
		if t, ok := n.(*tls.Conn); ok {
			n = t.NetConn()
		}
		_ = n.Close()
	}
}

// RTT implements Conn.
func (c *conn) RTT() time.Duration { return c.rtt }

// Exchange implements Conn: one RFC 8484 request (5.6). It uses POST, so that names stay
// out of the logs of a proxy.
func (c *conn) Exchange(ctx context.Context, wire []byte) (Reply, error) {
	credential := c.credential()
	if credential == "" {
		return Reply{}, errGone // the machine has left this server
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.target.DNS, bytes.NewReader(wire))
	if err != nil {
		return Reply{}, err
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Content-Type", mediaDNS)
	req.Header.Set("Accept", mediaDNS)
	req.Header.Set("User-Agent", agentName)
	resp, err := c.client.Do(req)
	if err != nil {
		return Reply{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Reply{}, &statusError{resp.StatusCode}
	}
	if media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || media != mediaDNS {
		return Reply{}, errors.New("the answer is no DNS message")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDNSReply+1))
	if err != nil {
		return Reply{}, err
	}
	m := new(dns.Msg)
	if len(body) > maxDNSReply || m.Unpack(body) != nil || !m.Response {
		return Reply{}, errors.New("the answer is not valid DNS")
	}
	if r, ok := refusalIn(m); ok {
		if r != deviceproto.RefusalRateLimited {
			return Reply{}, &Denied{r}
		}
		// It applies to this one query and is no sign of a broken server.
		limited := &dns.Msg{MsgHdr: m.MsgHdr, Question: m.Question}
		limited.Rcode = dns.RcodeServerFailure
		m = limited
	}
	tag := resp.Header.Get(deviceproto.HeaderConfig)
	if !deviceproto.ValidTag(tag) {
		tag = ""
	}
	return Reply{Msg: m, Tag: tag}, nil
}

func refusalIn(m *dns.Msg) (deviceproto.Refusal, bool) {
	opt := m.IsEdns0()
	if opt == nil {
		return "", false
	}
	for _, o := range opt.Option {
		if e, ok := o.(*dns.EDNS0_EDE); ok {
			if r, ok := deviceproto.ParseRefusal(m.Rcode, e.InfoCode, e.ExtraText); ok {
				return r, true
			}
		}
	}
	return "", false
}

// probeQuery is the query for the health name (5.7).
var probeQuery = func() []byte {
	m := new(dns.Msg)
	m.Question = []dns.Question{{Name: deviceproto.HealthName, Qtype: dns.TypeTXT, Qclass: dns.ClassINET}}
	m.RecursionDesired = true
	m.SetEdns0(1232, false)
	wire, err := m.Pack()
	if err != nil {
		panic(err)
	}
	return wire
}()

// Probe implements Conn. Every kudurru answers the health name, also one that did not
// look at the credential; only the third word shows that it did.
func (c *conn) Probe(ctx context.Context) error {
	_, err := c.probe(ctx)
	return err
}

func (c *conn) probe(ctx context.Context) (deviceproto.Health, error) {
	r, err := c.Exchange(ctx, probeQuery)
	switch {
	case err != nil:
		return deviceproto.Health{}, err
	case r.Msg.Rcode == dns.RcodeServerFailure:
		return deviceproto.Health{}, errDraining
	case r.Msg.Rcode != dns.RcodeSuccess || len(r.Msg.Answer) != 1:
		return deviceproto.Health{}, errors.New("the health name has no answer")
	}
	txt, ok := r.Msg.Answer[0].(*dns.TXT)
	if !ok || len(txt.Txt) != 1 {
		return deviceproto.Health{}, errors.New("the health name has no text")
	}
	h, ok := deviceproto.ParseHealth(txt.Txt[0])
	switch {
	case !ok:
		return deviceproto.Health{}, errors.New("this is not a kudurru server")
	case !h.Device:
		return deviceproto.Health{}, errIgnored
	}
	return h, nil
}

// firstProbe is the check of a race: it also learns the name of the node and how long a
// round trip takes.
func (c *conn) firstProbe(ctx context.Context) error {
	at := time.Now()
	h, err := c.probe(ctx)
	c.rtt, c.node = time.Since(at), h.Node
	return err
}
