package fake

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/miekg/dns"
)

// Resolver is the DNS server of a network, with a fixed set of records.
type Resolver struct {
	mu      sync.Mutex
	records map[string][]dns.RR // key: name in lower case and type
	asked   []string
	broken  bool
	tcpOnly bool
	closers []io.Closer
}

// ServeDNS starts a resolver on an address of the network, over UDP and TCP.
func (n *Net) ServeDNS(at netip.AddrPort, records ...string) (*Resolver, error) {
	pc, err := n.ListenPacket(at)
	if err != nil {
		return nil, err
	}
	l, err := n.Listen(at)
	if err != nil {
		return nil, errors.Join(err, pc.Close())
	}
	r := &Resolver{records: map[string][]dns.RR{}, closers: []io.Closer{pc, l}}
	if err := r.Set(records...); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	go r.serveUDP(pc)
	go r.serveTCP(l)
	return r, nil
}

// Close stops the resolver.
func (r *Resolver) Close() error {
	var errs []error
	for _, c := range r.closers {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
}

func key(name string, qtype uint16) string {
	return strings.ToLower(name) + "/" + dns.TypeToString[qtype]
}

// Set replaces the records of each name and type that it is given, in the form of a zone
// file: "dns.home.example. 60 IN A 203.0.113.7". The name "*." is every other name.
func (r *Resolver) Set(records ...string) error {
	fresh := map[string][]dns.RR{}
	for _, s := range records {
		rr, err := dns.NewRR(s)
		if err != nil {
			return err
		}
		k := key(rr.Header().Name, rr.Header().Rrtype)
		fresh[k] = append(fresh[k], rr)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, rrs := range fresh {
		r.records[k] = rrs
	}
	return nil
}

// Break makes every answer a SERVFAIL.
func (r *Resolver) Break(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.broken = on
}

// TCPOnly makes every UDP answer say "ask over TCP".
func (r *Resolver) TCPOnly(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tcpOnly = on
}

// Asked returns every name that was asked for so far, in lower case.
func (r *Resolver) Asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

// Saw reports whether somebody asked for the name.
func (r *Resolver) Saw(name string) bool {
	return slices.Contains(r.Asked(), dns.Fqdn(strings.ToLower(name)))
}

func (r *Resolver) answer(wire []byte, udp bool) []byte {
	q := new(dns.Msg)
	if q.Unpack(wire) != nil || len(q.Question) != 1 {
		return nil
	}
	question := q.Question[0]
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, strings.ToLower(question.Name))
	m := new(dns.Msg)
	m.SetReply(q)
	m.RecursionAvailable = true
	rrs := r.records[key(question.Name, question.Qtype)]
	if len(rrs) == 0 {
		rrs = r.records[key("*.", question.Qtype)]
	}
	switch {
	case r.broken:
		m.Rcode = dns.RcodeServerFailure
	case udp && r.tcpOnly:
		m.Truncated = true
	case len(rrs) > 0:
		for _, rr := range rrs {
			rr = dns.Copy(rr)
			rr.Header().Name = question.Name
			m.Answer = append(m.Answer, rr)
		}
	default:
		name := strings.ToLower(question.Name) + "/"
		m.Rcode = dns.RcodeNameError
		for k := range r.records {
			if strings.HasPrefix(k, name) {
				m.Rcode = dns.RcodeSuccess
			}
		}
	}
	out, err := m.Pack()
	if err != nil {
		return nil
	}
	return out
}

func (r *Resolver) serveUDP(pc net.PacketConn) {
	buf := make([]byte, 65535)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if out := r.answer(buf[:n], true); out != nil {
			_, _ = pc.WriteTo(out, from)
		}
	}
}

func (r *Resolver) serveTCP(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = c.Close() }()
			for {
				var size [2]byte
				if _, err := io.ReadFull(c, size[:]); err != nil {
					return
				}
				wire := make([]byte, binary.BigEndian.Uint16(size[:]))
				if _, err := io.ReadFull(c, wire); err != nil {
					return
				}
				out := r.answer(wire, false)
				if out == nil {
					return
				}
				if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(out))), out...)); err != nil { //nolint:gosec // G115: a DNS message has at most 65,535 bytes
					return
				}
			}
		}()
	}
}
