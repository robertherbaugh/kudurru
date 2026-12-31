package stub

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// DialFunc is platform.OS.Dial.
type DialFunc func(ctx context.Context, link int, network string, to netip.AddrPort) (net.Conn, error)

// Times of a query to the network's resolvers.
const (
	forwardTimeout = 1500 * time.Millisecond
	secondResolver = 300 * time.Millisecond
	silentRest     = 10 * time.Second
	otherCaseWait  = 100 * time.Millisecond
)

var errNoResolver = errors.New("the network has no DNS server")

// Forwarder asks the DNS servers of a link, over UDP and, for a truncated answer, TCP.
// Every query has a socket, a source port and an ID of its own and random upper and
// lower case, and the question of the answer is compared.
type Forwarder struct {
	dial DialFunc

	mu   sync.Mutex
	rest map[netip.AddrPort]time.Time // a silent server is not asked before
}

// NewForwarder returns a forwarder that opens its sockets with dial.
func NewForwarder(dial DialFunc) *Forwarder {
	return &Forwarder{dial: dial, rest: map[netip.AddrPort]time.Time{}}
}

// Exchange asks up to two servers of the link, the second one 300 ms later or as soon as
// the first failed, for at most 1.5 s in total. The answer has no OPT record and never
// the AD bit: a network cannot vouch for itself.
func (f *Forwarder) Exchange(ctx context.Context, link platform.Link, q dns.Question, checkingDisabled bool) (*dns.Msg, error) {
	servers := f.choose(link.Resolvers)
	if len(servers) == 0 {
		return nil, errNoResolver
	}
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	type result struct {
		m   *dns.Msg
		err error
	}
	results := make(chan result, len(servers))
	ask := func(at netip.AddrPort) {
		go func() {
			m, err := f.ask(ctx, link.Index, at, q, checkingDisabled)
			// Silence is a timeout that nobody caused by losing interest in the answer.
			if t := net.Error(nil); errors.As(err, &t) && t.Timeout() && !errors.Is(ctx.Err(), context.Canceled) {
				f.mu.Lock()
				f.rest[at] = time.Now().Add(silentRest)
				f.mu.Unlock()
			}
			results <- result{m, err}
		}()
	}
	ask(servers[0])
	next, running := 1, 1
	timer := time.NewTimer(secondResolver)
	defer timer.Stop()
	var last result
	for running > 0 || next < len(servers) {
		if running == 0 {
			ask(servers[next])
			next, running = next+1, 1
		}
		select {
		case <-timer.C:
			if next < len(servers) {
				ask(servers[next])
				next, running = next+1, running+1
			}
		case r := <-results:
			running--
			// Another server may do better than one that cannot answer.
			if r.err == nil && r.m.Rcode != dns.RcodeServerFailure && r.m.Rcode != dns.RcodeRefused {
				return r.m, nil
			}
			if last.m == nil {
				last = r
			}
		}
	}
	return last.m, last.err
}

// choose returns two servers that are not resting. A single one is asked twice, which
// makes up for a lost packet.
func (f *Forwarder) choose(servers []netip.AddrPort) []netip.AddrPort {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	var awake []netip.AddrPort
	for _, s := range servers {
		if !now.Before(f.rest[s]) {
			delete(f.rest, s)
			awake = append(awake, s)
		}
	}
	if len(awake) == 0 {
		awake = servers
	}
	if len(awake) == 1 {
		return []netip.AddrPort{awake[0], awake[0]}
	}
	return awake[:min(2, len(awake))]
}

func (f *Forwarder) ask(ctx context.Context, link int, at netip.AddrPort, question dns.Question, checkingDisabled bool) (*dns.Msg, error) {
	q := new(dns.Msg)
	q.Id = dns.Id()
	q.RecursionDesired, q.CheckingDisabled = true, checkingDisabled
	question.Name = mixCase(question.Name)
	q.Question = []dns.Question{question}
	wire, err := q.Pack()
	if err != nil {
		return nil, err
	}
	m, err := f.overUDP(ctx, link, at, q, wire)
	if err == nil && m.Truncated {
		m, err = f.overTCP(ctx, link, at, q, wire)
	}
	if err != nil {
		return nil, err
	}
	m.AuthenticatedData = false
	m.Extra = withoutOPT(m.Extra)
	return m, nil
}

func (f *Forwarder) open(ctx context.Context, link int, network string, at netip.AddrPort) (net.Conn, func(), error) {
	c, err := f.dial(ctx, link, network, at)
	if err != nil {
		return nil, nil, err
	}
	if d, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(d)
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Unix(1, 0)) })
	return c, func() { stop(); _ = c.Close() }, nil
}

func (f *Forwarder) overUDP(ctx context.Context, link int, at netip.AddrPort, q *dns.Msg, wire []byte) (*dns.Msg, error) {
	c, done, err := f.open(ctx, link, "udp", at)
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err := c.Write(wire); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	var loose *dns.Msg
	for {
		n, err := c.Read(buf)
		if err != nil {
			if loose != nil {
				return loose, nil
			}
			return nil, err
		}
		m := new(dns.Msg)
		if m.Unpack(buf[:n]) != nil || !answers(q, m) {
			continue // a stranger's packet, or a late one
		}
		if m.Question[0].Name == q.Question[0].Name {
			return m, nil
		}
		// Some servers change the case. Such an answer counts when no exact one follows.
		if loose == nil {
			loose = m
			_ = c.SetReadDeadline(time.Now().Add(otherCaseWait))
		}
	}
}

func (f *Forwarder) overTCP(ctx context.Context, link int, at netip.AddrPort, q *dns.Msg, wire []byte) (*dns.Msg, error) {
	c, done, err := f.open(ctx, link, "tcp", at)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := writeFramed(c, wire); err != nil {
		return nil, err
	}
	in, err := readFramed(c)
	if err != nil {
		return nil, err
	}
	m := new(dns.Msg)
	if err := m.Unpack(in); err != nil {
		return nil, err
	}
	if !answers(q, m) {
		return nil, errors.New("the answer belongs to another question")
	}
	return m, nil
}

// answers compares ID and question; the case of the name is the caller's.
func answers(q, m *dns.Msg) bool {
	return m.Response && m.Id == q.Id && len(m.Question) == 1 &&
		m.Question[0].Qtype == q.Question[0].Qtype && m.Question[0].Qclass == q.Question[0].Qclass &&
		strings.EqualFold(m.Question[0].Name, q.Question[0].Name)
}

func readFramed(r io.Reader) ([]byte, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err := io.ReadFull(r, b)
	return b, err
}

func writeFramed(w io.Writer, b []byte) error {
	if len(b) > dns.MaxMsgSize-1 {
		return errors.New("the message is too long")
	}
	_, err := w.Write(append(binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(b)), uint16(len(b))), b...)) //nolint:gosec // G115: checked above
	return err
}

// mixCase gives every letter a random case: bits that somebody who cannot see the query
// has to guess.
func mixCase(name string) string {
	b := []byte(name)
	for i, c := range b {
		if (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') && rand.IntN(2) == 0 { //nolint:gosec // G404: ChaCha8 with a random seed
			b[i] = c ^ 0x20
		}
	}
	return string(b)
}

func withoutOPT(rrs []dns.RR) []dns.RR {
	out := rrs[:0]
	for _, rr := range rrs {
		if rr.Header().Rrtype != dns.TypeOPT {
			out = append(out, rr)
		}
	}
	return out
}

// Addresses asks a link for the IPv6 and IPv4 addresses of a host.
func (f *Forwarder) Addresses(ctx context.Context, link platform.Link, host string) ([]netip.Addr, error) {
	type result struct {
		addrs []netip.Addr
		err   error
	}
	results := make(chan result, 2)
	for _, qtype := range []uint16{dns.TypeAAAA, dns.TypeA} {
		go func() {
			m, err := f.Exchange(ctx, link, dns.Question{Name: dns.Fqdn(host), Qtype: qtype, Qclass: dns.ClassINET}, false)
			if err != nil {
				results <- result{err: err}
				return
			}
			results <- result{addrs: addresses(m)}
		}()
	}
	var out []netip.Addr
	var err error
	for range 2 {
		r := <-results
		out = append(out, r.addrs...)
		if r.err != nil {
			err = r.err
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	if err == nil {
		err = errors.New("the name has no address")
	}
	return nil, err
}

func addresses(m *dns.Msg) []netip.Addr {
	var out []netip.Addr
	for _, rr := range m.Answer {
		var raw []byte
		switch rr := rr.(type) {
		case *dns.A:
			raw = rr.A.To4()
		case *dns.AAAA:
			raw = rr.AAAA.To16()
		}
		if a, ok := netip.AddrFromSlice(raw); ok && !a.IsUnspecified() && !a.IsMulticast() {
			out = append(out, a)
		}
	}
	return out
}
