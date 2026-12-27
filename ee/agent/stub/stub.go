// Package stub is the DNS server on the loopback address of the machine
// (dev-docs/device-agent.md 11.4): it decides for each name whether the owner's server,
// the network or a VPN answers it, and keeps answers for a short time in memory. What
// the server and the state are, it learns from the engine as a Plan.
//
// The package has no build tags and starts no process. It never writes a name anywhere,
// neither to disk nor to a log; Trace hands lines to an administrator's terminal.
package stub

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// ErrDown is what Options.Server returns when the server is not usable. A new plan is
// published before or a moment later; the query then takes the way of that plan.
var ErrDown = errors.New("the server is not reachable")

const (
	maxQueries = 512 // at the same time; more are answered with SERVFAIL
	// udpSize is what the agent offers in EDNS, to the server and to programs.
	udpSize = 1232
	// queryMax is how long a program waits at most, whatever happens meanwhile: changes of
	// the plan, a second question for the addresses of a NAT64 network, a slow server.
	queryMax = 4 * time.Second
	// planWait is how long the plan after a loss may take: the engine may be writing a file.
	planWait = 500 * time.Millisecond
	// lastingQuery bounds an exchange that several programs wait for.
	lastingQuery = 6 * time.Second
)

// Options configures New. Plan, Server and Dial are required.
type Options struct {
	// Plan returns the newest plan, never nil.
	Plan func() *Plan
	// Server asks the owner's server with a query of ID 0. It returns ErrDown when the
	// server is not usable.
	Server func(ctx context.Context, wire []byte) (*dns.Msg, error)
	// Dial opens sockets to the network's resolvers.
	Dial DialFunc
}

// Stub answers the queries of the system.
type Stub struct {
	opts    Options
	forward *Forwarder
	server  *cache
	network *cache
	slots   chan struct{}
	last    atomic.Int64 // Unix time in milliseconds of the last query of a program

	mu      sync.Mutex
	flights map[flightKey]*flight
	probes  map[string]chan struct{}
	traces  map[chan Line]struct{}
}

// flightKey: equal questions on the same way share one exchange, unless the cache of that
// way was emptied in between.
type flightKey struct {
	question
	kind Kind
	link int
	age  uint64
}

type flight struct {
	done chan struct{}
	msg  *dns.Msg
	err  error
}

// Line is one query for the trace.
type Line struct {
	Name, Type, Way, Answer string
	Took                    time.Duration
}

// New returns a stub that does not listen yet.
func New(opts Options) *Stub {
	return &Stub{
		opts: opts, forward: NewForwarder(opts.Dial),
		server: newCache(serverTTL, negativeTTL, staleFor), network: newCache(networkTTL, networkTTL, 0),
		slots: make(chan struct{}, maxQueries), flights: map[flightKey]*flight{},
		probes: map[string]chan struct{}{}, traces: map[chan Line]struct{}{},
	}
}

// Forwarder is the way to the network's resolvers, for the engine's own lookups.
func (s *Stub) Forwarder() *Forwarder { return s.forward }

// FlushServer drops every answer of the server: its settings have changed.
func (s *Stub) FlushServer() { s.server.clear() }

// FlushNetwork drops every answer of the network, on a change of the network and when
// the server is in use again.
func (s *Stub) FlushNetwork() { s.network.clear() }

// LastQuery is when a program asked for something, the zero time if none did.
func (s *Stub) LastQuery() time.Time {
	ms := s.last.Load()
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// Expect returns a channel that is closed when a query for the name arrives, which must
// be a name under ProbeZone. forget ends the wait.
func (s *Stub) Expect(name string) (arrived <-chan struct{}, forget func()) {
	name = strings.ToLower(dns.Fqdn(name))
	ch := make(chan struct{})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probes[name] = ch
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.probes, name)
	}
}

func (s *Stub) arrive(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.probes[name]; ch != nil {
		close(ch)
		delete(s.probes, name)
	}
}

// Trace returns a line for each query until ctx ends. A reader that is slow misses
// lines; the queries do not wait for it.
func (s *Stub) Trace(ctx context.Context) <-chan Line {
	ch := make(chan Line, 256)
	s.mu.Lock()
	s.traces[ch] = struct{}{}
	s.mu.Unlock()
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.traces, ch)
		close(ch)
	})
	return ch
}

func (s *Stub) trace(q dns.Question, w Way, rcode int, started time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.traces) == 0 {
		return
	}
	way := w.Kind.String()
	if w.Kind == KindNetwork {
		way += " (" + w.Link.Name + ")"
	}
	line := Line{Name: q.Name, Type: dns.TypeToString[q.Qtype], Way: way, Answer: dns.RcodeToString[rcode], Took: time.Since(started)}
	for ch := range s.traces {
		select {
		case ch <- line:
		default:
		}
	}
}

// Handle answers one query in wire form; nil means that the packet deserves no answer.
// The listeners use it, and so will a system that hands over its queries without one.
func (s *Stub) Handle(ctx context.Context, wire []byte, tcp bool) []byte {
	if len(wire) < 12 || wire[2]&0x80 != 0 { // no header, or an answer
		return nil
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return failure(wire, dns.RcodeServerFailure)
	}
	q := new(dns.Msg)
	if err := q.Unpack(wire); err != nil {
		return failure(wire, dns.RcodeFormatError)
	}
	size := dns.MaxMsgSize - 1
	if !tcp {
		size = dns.MinMsgSize
		if opt := q.IsEdns0(); opt != nil {
			size = max(size, min(int(opt.UDPSize()), 4096))
		}
	}
	var a *dns.Msg
	switch {
	case q.Opcode != dns.OpcodeQuery:
		return failure(wire, dns.RcodeNotImplemented)
	case len(q.Question) != 1 || q.Question[0].Qtype == dns.TypeNone || q.Question[0].Qclass == 0: // Unpack accepts a question that is cut off
		return failure(wire, dns.RcodeFormatError)
	case q.Question[0].Qtype == dns.TypeAXFR || q.Question[0].Qtype == dns.TypeIXFR:
		a = answer(dns.RcodeRefused)
	default:
		a = s.resolve(ctx, q)
	}
	return finish(q, a, size)
}

// failure answers without a complete message, from the header alone.
func failure(wire []byte, rcode int) []byte {
	out := make([]byte, 12)
	copy(out, wire[:4])
	out[2] = out[2]&0x79 | 0x80      // keep opcode and RD, set QR
	out[3] = 0x80 | byte(rcode&0x0f) //nolint:gosec // G115: four bits
	return out                       // all counts are zero
}

func answer(rcode int) *dns.Msg { return &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Rcode: rcode}} }

// refusal is a SERVFAIL that says why.
func refusal(text string) *dns.Msg {
	m := answer(dns.RcodeServerFailure)
	addEDE(m, dns.ExtendedErrorCodeNetworkError, text)
	return m
}

func addEDE(m *dns.Msg, code uint16, text string) {
	opt := m.IsEdns0()
	if opt == nil {
		opt = &dns.OPT{Hdr: dns.RR_Header{Name: ".", Rrtype: dns.TypeOPT}}
		m.Extra = append(m.Extra, opt)
	}
	opt.Option = append(opt.Option, &dns.EDNS0_EDE{InfoCode: code, ExtraText: text})
}

func (s *Stub) resolve(ctx context.Context, q *dns.Msg) *dns.Msg {
	ctx, cancel := context.WithTimeout(ctx, queryMax)
	defer cancel()
	started, asked := time.Now(), q.Question[0]
	key := question{name: strings.ToLower(asked.Name), qtype: asked.Qtype, qclass: asked.Qclass, cd: q.CheckingDisabled}
	if opt := q.IsEdns0(); opt != nil {
		key.do = opt.Do()
	}
	if !under(strings.TrimSuffix(key.name, "."), ProbeZone) {
		s.last.Store(started.UnixMilli())
	}
	var a *dns.Msg
	var w Way
	// A plan can change while a query is under way: then it takes the new way.
	for range 8 {
		p := s.opts.Plan()
		if w = p.Route(key.name); w.Kind == KindHold {
			if hold(ctx, p, started) {
				continue
			}
			w = p.afterHold()
		}
		var again bool
		if a, again = s.take(ctx, p, w, key); !again || !superseded(ctx, p) {
			break
		}
	}
	if a == nil {
		a = refusal("Kudurru Agent: your server cannot be reached")
	}
	s.trace(asked, w, a.Rcode, started)
	return a
}

// superseded waits until a newer plan is there, because the server was lost under this one:
// the plan that says so is on its way, and until then this one would lead to the server
// again and again.
func superseded(ctx context.Context, p *Plan) bool {
	t := time.NewTimer(planWait)
	defer t.Stop()
	select {
	case <-p.Superseded:
		return true
	case <-t.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// hold waits until a newer plan is there; false means that the time is over. A query
// waits only once for HoldMax, also when the network goes on changing.
func hold(ctx context.Context, p *Plan, started time.Time) bool {
	left := min(time.Until(p.HoldUntil), HoldMax-time.Since(started))
	if left <= 0 {
		return false
	}
	t := time.NewTimer(left)
	defer t.Stop()
	select {
	case <-p.Superseded:
		return true
	case <-t.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// take goes one way. again is true when the server was lost on it.
func (s *Stub) take(ctx context.Context, p *Plan, w Way, q question) (a *dns.Msg, again bool) {
	switch w.Kind {
	case KindLocal:
		s.arrive(q.name)
		return local(q), false
	case KindNotThere:
		return answer(dns.RcodeNameError), false
	case KindStale:
		if m := s.server.stale(q); m != nil {
			addEDE(m, dns.ExtendedErrorCodeStaleAnswer, "")
			return m, false
		}
		return nil, false
	case KindServer:
		m, err := s.ask(ctx, p, w, q)
		switch {
		case errors.Is(err, ErrDown):
			return nil, true
		case err != nil:
			return refusal("Kudurru Agent: your server did not answer in time"), false
		}
		return m, false
	case KindNetwork:
		m, err := s.ask(ctx, p, w, q)
		if err != nil {
			return refusal("Kudurru Agent: this network's DNS did not answer"), false
		}
		return m, false
	default:
		return refusal("Kudurru Agent: this network has no DNS server"), false
	}
}

// local answers a steering probe. Only its arrival counts, not this answer.
func local(q question) *dns.Msg {
	m := answer(dns.RcodeSuccess)
	if q.qtype == dns.TypeA {
		m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.name, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: []byte{127, 0, 0, 55}}}
	}
	return m
}

// ask takes an answer from the cache or from the server or link of w, and adds the
// addresses of a network that has IPv6 only. The result belongs to the caller.
func (s *Stub) ask(ctx context.Context, p *Plan, w Way, q question) (*dns.Msg, error) {
	m, err := s.fetch(ctx, w, q)
	if err != nil || !p.NAT64.IsValid() || q.qtype != dns.TypeAAAA || q.do || m.Rcode != dns.RcodeSuccess || hasType(m, dns.TypeAAAA) {
		return m, err
	}
	q.qtype = dns.TypeA
	a, err := s.fetch(ctx, w, q)
	if err != nil || a.Rcode != dns.RcodeSuccess {
		return m, nil //nolint:nilerr // the answer without an address is valid
	}
	if out := synthesize(p.NAT64, m, a); out != nil {
		return out, nil
	}
	return m, nil
}

func hasType(m *dns.Msg, t uint16) bool {
	for _, rr := range m.Answer {
		if rr.Header().Rrtype == t {
			return true
		}
	}
	return false
}

func (s *Stub) fetch(ctx context.Context, w Way, q question) (*dns.Msg, error) {
	c, get := s.server, s.fromServer
	if w.Kind == KindNetwork {
		c, get = s.network, func(ctx context.Context, q question) (*dns.Msg, error) { return s.fromLink(ctx, w.Link, q) }
	}
	// Answers of a VPN and of the default link must not mix, so only the default way of
	// the network is cached; a VPN is near and keeps its own cache.
	cached := w.Kind == KindServer || w.Link.Kind != platform.LinkVPN
	if cached {
		if m := c.get(q); m != nil {
			return m, nil
		}
	}
	key := flightKey{question: q, kind: w.Kind, link: w.Link.Index, age: c.ageNow()}
	s.mu.Lock()
	f := s.flights[key]
	if f == nil {
		f = &flight{done: make(chan struct{})}
		s.flights[key] = f
		// The exchange goes on when the program that started it gives up: others wait.
		go func() {
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastingQuery)
			defer cancel()
			f.msg, f.err = get(fctx, q)
			if f.err == nil {
				if cached {
					c.put(q, f.msg, key.age)
				} else {
					c.limit(f.msg)
				}
			}
			s.mu.Lock()
			delete(s.flights, key)
			s.mu.Unlock()
			close(f.done)
		}()
	}
	s.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.msg.Copy(), nil
}

// fromServer asks the owner's server. The query is built anew: ID 0, EDNS always (the
// agent needs the extended errors), and nothing of what the program put into its own
// OPT record, such as a cookie or its subnet.
func (s *Stub) fromServer(ctx context.Context, q question) (*dns.Msg, error) {
	m := &dns.Msg{MsgHdr: dns.MsgHdr{RecursionDesired: true, AuthenticatedData: true, CheckingDisabled: q.cd}}
	m.Question = []dns.Question{{Name: q.name, Qtype: q.qtype, Qclass: q.qclass}}
	m.SetEdns0(udpSize, q.do)
	wire, err := m.Pack()
	if err != nil {
		return nil, err
	}
	a, err := s.opts.Server(ctx, wire)
	if err != nil {
		return nil, err
	}
	if !answers(m, a) {
		return nil, errors.New("the answer belongs to another question")
	}
	return a, nil
}

func (s *Stub) fromLink(ctx context.Context, l platform.Link, q question) (*dns.Msg, error) {
	return s.forward.Exchange(ctx, l, dns.Question{Name: q.name, Qtype: q.qtype, Qclass: q.qclass}, q.cd)
}

// finish gives the answer the form that the program asked for: its ID, its spelling of
// the name, EDNS only when it sent some, and no more bytes than it can take.
func finish(q, a *dns.Msg, size int) []byte {
	asked := q.Question[0]
	r := *a
	r.MsgHdr = dns.MsgHdr{
		Id: q.Id, Response: true, Opcode: q.Opcode, RecursionDesired: q.RecursionDesired, RecursionAvailable: true,
		CheckingDisabled: q.CheckingDisabled, Rcode: a.Rcode,
	}
	r.Question = []dns.Question{asked}
	r.Compress = true
	for _, rr := range r.Answer {
		if h := rr.Header(); h.Name != asked.Name && strings.EqualFold(h.Name, asked.Name) {
			h.Name = asked.Name
		}
	}
	var errs []dns.EDNS0
	if opt := a.IsEdns0(); opt != nil {
		for _, o := range opt.Option {
			if ede, ok := o.(*dns.EDNS0_EDE); ok {
				errs = append(errs, ede) // dig then shows why a name is blocked
			}
		}
	}
	r.Extra = withoutOPT(append([]dns.RR(nil), a.Extra...))
	opt := q.IsEdns0()
	r.AuthenticatedData = a.AuthenticatedData && (q.AuthenticatedData || opt != nil && opt.Do())
	if opt != nil {
		r.SetEdns0(udpSize, opt.Do())
		out := r.IsEdns0()
		out.Option = errs
	} else if r.Rcode > 0x0f {
		r.Rcode = dns.RcodeServerFailure // needs an OPT record
	}
	r.Truncate(size)
	wire, err := r.Pack()
	if err != nil {
		wire, _ = new(dns.Msg).SetRcode(q, dns.RcodeServerFailure).Pack()
	}
	return wire
}
