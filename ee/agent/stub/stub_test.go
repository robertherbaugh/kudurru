package stub

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
)

var (
	me     = netip.MustParseAddr("192.0.2.50")
	router = netip.MustParseAddrPort("192.0.2.1:53")
	backup = netip.MustParseAddrPort("192.0.2.2:53")
	atStub = netip.MustParseAddrPort("127.0.0.55:53")
)

// bench is a stub in a network, with a server that is a function.
type bench struct {
	t      *testing.T
	net    *fake.Net
	router *fake.Resolver
	stub   *Stub

	mu     sync.Mutex
	plan   *Plan
	super  chan struct{} // Plan.Superseded
	server func(q *dns.Msg) (*dns.Msg, error)
	asked  int
}

func inBench(t *testing.T, f func(t *testing.T, b *bench)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b := &bench{t: t, net: fake.NewNet(), super: make(chan struct{}), server: records("*. 300 IN A 198.51.100.1")}
		var err error
		if b.router, err = b.net.ServeDNS(router, "*. 300 IN A 192.0.2.77"); err != nil {
			t.Fatal(err)
		}
		b.plan = &Plan{Mode: ToServer, Links: []platform.Link{{Index: 1, Name: "eth0", Default: true, Resolvers: []netip.AddrPort{router}}}, Superseded: b.super}
		b.stub = New(Options{
			Plan: func() *Plan { b.mu.Lock(); defer b.mu.Unlock(); return b.plan },
			Server: func(_ context.Context, wire []byte) (*dns.Msg, error) {
				q := new(dns.Msg)
				if err := q.Unpack(wire); err != nil {
					return nil, err
				}
				b.mu.Lock()
				b.asked++
				f := b.server
				b.mu.Unlock()
				return f(q)
			},
			Dial: func(ctx context.Context, _ int, network string, to netip.AddrPort) (net.Conn, error) {
				return b.net.Dial(ctx, network, me, to)
			},
		})
		defer func() {
			_ = b.router.Close()
			time.Sleep(10 * time.Second) // exchanges that nobody waits for any more
		}()
		f(t, b)
	})
}

// records is a server with these records; "*." is every other name.
func records(rrs ...string) func(*dns.Msg) (*dns.Msg, error) {
	return func(q *dns.Msg) (*dns.Msg, error) {
		m := new(dns.Msg)
		m.SetReply(q)
		for _, s := range rrs {
			rr, err := dns.NewRR(s)
			if err != nil {
				return nil, err
			}
			if h := rr.Header(); h.Rrtype == q.Question[0].Qtype && (h.Name == "*." || strings.EqualFold(h.Name, q.Question[0].Name)) {
				h.Name = q.Question[0].Name
				m.Answer = append(m.Answer, rr)
			}
		}
		return m, nil
	}
}

// change publishes another plan, as the engine does.
func (b *bench) change(f func(*Plan)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, old := *b.plan, b.super
	b.super = make(chan struct{})
	p.Superseded = b.super
	f(&p)
	b.plan = &p
	close(old)
}

func (b *bench) count() int { b.mu.Lock(); defer b.mu.Unlock(); return b.asked }

func (b *bench) ask(name string, qtype uint16, tune ...func(*dns.Msg)) *dns.Msg {
	b.t.Helper()
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(name), qtype)
	for _, f := range tune {
		f(q)
	}
	wire, err := q.Pack()
	if err != nil {
		b.t.Fatal(err)
	}
	out := b.stub.Handle(b.t.Context(), wire, true)
	m := new(dns.Msg)
	if err := m.Unpack(out); err != nil {
		b.t.Fatalf("answer for %s: %v", name, err)
	}
	if m.Id != q.Id || !m.Response || len(m.Question) != 1 || m.Question[0] != q.Question[0] {
		b.t.Fatalf("answer for another question: %v", m)
	}
	return m
}

func address(m *dns.Msg) string {
	for _, rr := range m.Answer {
		switch rr := rr.(type) {
		case *dns.A:
			return rr.A.String()
		case *dns.AAAA:
			return rr.AAAA.String()
		}
	}
	return dns.RcodeToString[m.Rcode]
}

func (b *bench) expect(name, want string) {
	b.t.Helper()
	if got := address(b.ask(name, dns.TypeA)); got != want {
		b.t.Fatalf("%s = %s, want %s", name, got, want)
	}
}

// TestCaches: answers of the server live at most 60 seconds, those of the network 10, and
// neither is ever given for the other.
func TestCaches(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		if m := b.ask("a.example", dns.TypeA); m.Answer[0].Header().Ttl != 60 {
			t.Fatalf("TTL = %d", m.Answer[0].Header().Ttl)
		}
		time.Sleep(59 * time.Second)
		if m := b.ask("A.Example", dns.TypeA); m.Answer[0].Header().Ttl != 1 || m.Answer[0].Header().Name != "A.Example." || b.count() != 1 {
			t.Fatalf("answer = %v, asked %d times", m, b.count())
		}
		time.Sleep(time.Second)
		b.expect("a.example", "198.51.100.1")
		if b.count() != 2 {
			t.Fatalf("asked %d times", b.count())
		}
		b.ask("a.example", dns.TypeA, func(m *dns.Msg) { m.SetEdns0(1232, true) }) // DNSSEC is another question
		b.ask("a.example", dns.TypeA, func(m *dns.Msg) { m.CheckingDisabled = true })
		b.ask("a.example", dns.TypeTXT)
		if b.count() != 5 {
			t.Fatalf("asked %d times", b.count())
		}
		time.Sleep(29 * time.Second)
		b.ask("a.example", dns.TypeTXT) // it had no answer: 30 seconds
		if b.count() != 5 {
			t.Fatal("a negative answer was not kept")
		}
		time.Sleep(time.Second)
		b.ask("a.example", dns.TypeTXT)
		if b.count() != 6 {
			t.Fatal("a negative answer was kept too long")
		}

		b.change(func(p *Plan) { p.Mode = ToNetwork })
		b.expect("a.example", "192.0.2.77")
		n := len(b.router.Asked())
		time.Sleep(9 * time.Second)
		b.expect("a.example", "192.0.2.77")
		if len(b.router.Asked()) != n {
			t.Fatal("the network was asked again within 10 seconds")
		}
		time.Sleep(time.Second)
		b.expect("a.example", "192.0.2.77")
		if len(b.router.Asked()) == n {
			t.Fatal("an answer of the network was kept too long")
		}
		b.change(func(p *Plan) { p.Mode = ToServer })
		b.expect("a.example", "198.51.100.1")
		asked := b.count()
		b.stub.FlushServer()
		b.expect("a.example", "198.51.100.1")
		if b.count() != asked+1 {
			t.Fatal("the cache was not emptied")
		}
	})
}

// TestStale: a closed group without its server gets old answers for a day, never one that
// said nothing, and else a SERVFAIL with a reason.
func TestStale(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		b.expect("a.example", "198.51.100.1")
		b.server = func(q *dns.Msg) (*dns.Msg, error) { return new(dns.Msg).SetRcode(q, dns.RcodeServerFailure), nil }
		b.ask("broken.example", dns.TypeA)
		b.change(func(p *Plan) { p.Mode, p.Closed = ToStale, true })
		edns := func(m *dns.Msg) { m.SetEdns0(1232, false) }
		time.Sleep(23 * time.Hour)
		m := b.ask("a.example", dns.TypeA, edns)
		if address(m) != "198.51.100.1" || m.Answer[0].Header().Ttl != staleTTL || ede(m) != dns.ExtendedErrorCodeStaleAnswer {
			t.Fatalf("answer = %v", m)
		}
		for _, name := range []string{"broken.example", "other.example"} {
			if m := b.ask(name, dns.TypeA, edns); m.Rcode != dns.RcodeServerFailure || ede(m) != dns.ExtendedErrorCodeNetworkError {
				t.Fatalf("%s: %v", name, m)
			}
		}
		time.Sleep(time.Hour)
		if m := b.ask("a.example", dns.TypeA); m.Rcode != dns.RcodeServerFailure {
			t.Fatalf("a day later: %v", m)
		}
		if len(b.router.Asked()) != 0 {
			t.Fatalf("the network was asked for %q", b.router.Asked())
		}
	})
}

func ede(m *dns.Msg) uint16 {
	if opt := m.IsEdns0(); opt != nil {
		for _, o := range opt.Option {
			if e, ok := o.(*dns.EDNS0_EDE); ok {
				return e.InfoCode
			}
		}
	}
	return 0xffff
}

// TestShared: equal questions at the same time share one exchange, and it goes on when the
// program that began it gives up.
func TestShared(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		slow := records("*. 60 IN A 198.51.100.1")
		b.server = func(q *dns.Msg) (*dns.Msg, error) { time.Sleep(time.Second); return slow(q) }
		q := new(dns.Msg).SetQuestion("a.example.", dns.TypeA)
		wire, _ := q.Pack()
		impatient, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		var all sync.WaitGroup
		all.Go(func() { b.stub.Handle(impatient, wire, true) })
		synctest.Wait()
		for range 50 {
			all.Go(func() { b.expect("a.example", "198.51.100.1") })
		}
		all.Wait()
		if b.count() != 1 {
			t.Fatalf("asked %d times", b.count())
		}
	})
}

// TestHold: a query waits for the first connection, at most 1.5 seconds, and then the fail
// mode decides.
func TestHold(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		hold := func(closed bool) {
			b.change(func(p *Plan) { p.Mode, p.Closed, p.HoldUntil = Hold, closed, time.Now().Add(HoldMax) })
		}
		hold(false)
		start := time.Now()
		go func() { time.Sleep(400 * time.Millisecond); b.change(func(p *Plan) { p.Mode = ToServer }) }()
		b.expect("a.example", "198.51.100.1")
		if took := time.Since(start); took != 400*time.Millisecond {
			t.Fatalf("it took %v", took)
		}
		for closed, want := range map[bool]string{false: "192.0.2.77", true: "SERVFAIL"} {
			hold(closed)
			start = time.Now()
			b.expect("b.example", want)
			if took := time.Since(start); took != HoldMax {
				t.Fatalf("closed %v: it took %v", closed, took)
			}
			b.expect("c.example", want) // later ones do not wait at all
			if took := time.Since(start); took != HoldMax {
				t.Fatalf("closed %v: the second one waited too", closed)
			}
		}
	})
}

// TestServerLost: a query that was under way takes the way of the new state.
func TestServerLost(t *testing.T) {
	inBench(t, func(_ *testing.T, b *bench) {
		b.server = func(*dns.Msg) (*dns.Msg, error) {
			b.change(func(p *Plan) { p.Mode = ToNetwork })
			return nil, ErrDown
		}
		b.expect("a.example", "192.0.2.77")
		b.change(func(p *Plan) { p.Mode = ToServer })
		b.server = func(*dns.Msg) (*dns.Msg, error) { return nil, errors.New("late") }
		b.expect("b.example", "SERVFAIL")
		// A server that never says that it is back must not keep a query for ever.
		b.server = func(*dns.Msg) (*dns.Msg, error) { return nil, ErrDown }
		b.expect("c.example", "SERVFAIL")
		// An answer to another question is none.
		b.server = func(q *dns.Msg) (*dns.Msg, error) {
			q.Question[0].Name = "evil.example."
			return records("*. 60 IN A 203.0.113.66")(q)
		}
		b.expect("d.example", "SERVFAIL")
	})
}

// TestPlanAfterTheLoss: the server is lost, and the engine needs a moment to say so. The
// queries of that moment wait for the new plan instead of failing.
func TestPlanAfterTheLoss(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		b.server = func(*dns.Msg) (*dns.Msg, error) { return nil, ErrDown }
		time.AfterFunc(300*time.Millisecond, func() { b.change(func(p *Plan) { p.Mode = ToNetwork }) })
		at := time.Now()
		b.expect("a.example", "192.0.2.77")
		if took := time.Since(at); took != 300*time.Millisecond {
			t.Fatalf("it took %v", took)
		}
		// And a plan that never comes keeps nobody for long.
		b.change(func(p *Plan) { p.Mode = ToServer })
		at = time.Now()
		b.expect("b.example", "SERVFAIL")
		if took := time.Since(at); took != planWait {
			t.Fatalf("it took %v", took)
		}
	})
}

// TestForm: what the program sees is an answer to its own query, and the server sees
// nothing of the program but the question.
func TestForm(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		var seen *dns.Msg
		b.server = func(q *dns.Msg) (*dns.Msg, error) {
			seen = q
			m, err := records("*. 60 IN A 0.0.0.0")(q)
			m.AuthenticatedData = true
			m.SetEdns0(4096, true)
			m.IsEdns0().Option = []dns.EDNS0{&dns.EDNS0_EDE{InfoCode: dns.ExtendedErrorCodeBlocked, ExtraText: "blocked by ads"}, &dns.EDNS0_COOKIE{Code: dns.EDNS0COOKIE, Cookie: "00"}}
			return m, err
		}
		curious := func(m *dns.Msg) {
			m.SetEdns0(1400, true)
			m.IsEdns0().Option = []dns.EDNS0{
				&dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.IP{192, 168, 1, 77}}, &dns.EDNS0_COOKIE{Code: dns.EDNS0COOKIE, Cookie: "0011223344556677"},
			}
		}
		m := b.ask("wWw.Example.oRG", dns.TypeA, curious)
		if seen.Id != 0 || seen.Question[0].Name != "www.example.org." || len(seen.IsEdns0().Option) != 0 || !seen.IsEdns0().Do() {
			t.Fatalf("the server saw %v", seen)
		}
		if ede(m) != dns.ExtendedErrorCodeBlocked || len(m.IsEdns0().Option) != 1 || !m.AuthenticatedData || !m.RecursionAvailable || m.Answer[0].Header().Name != "wWw.Example.oRG." {
			t.Fatalf("answer = %v", m)
		}
		if m := b.ask("www.example.org", dns.TypeA); m.IsEdns0() != nil || m.AuthenticatedData {
			t.Fatalf("without EDNS and AD: %v", m)
		}
		if m := b.ask("www.example.org", dns.TypeAXFR); m.Rcode != dns.RcodeRefused {
			t.Fatalf("AXFR: %v", m)
		}

		// More than fits: the program comes back over TCP.
		var many []string
		for i := range 60 {
			many = append(many, fmt.Sprintf("*. 60 IN A 198.51.100.%d", i))
		}
		b.server = records(many...)
		q := new(dns.Msg).SetQuestion("many.example.", dns.TypeA)
		wire, _ := q.Pack()
		for _, c := range []struct {
			tcp  bool
			size uint16
			most int
			cut  bool
		}{{false, 0, 512, true}, {false, 800, 800, true}, {false, 60000, 4096, false}, {true, 0, 65535, false}} {
			ask := wire
			if c.size > 0 {
				big := q.Copy()
				big.SetEdns0(c.size, false)
				ask, _ = big.Pack()
			}
			out := b.stub.Handle(t.Context(), ask, c.tcp)
			m := new(dns.Msg)
			if err := m.Unpack(out); err != nil || len(out) > c.most || m.Truncated != c.cut {
				t.Fatalf("%+v: %d bytes, cut %v, %v", c, len(out), m.Truncated, err)
			}
		}
	})
}

// TestBadPackets: garbage gets no answer or a short one, and never reaches anybody.
func TestBadPackets(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		good, _ := new(dns.Msg).SetQuestion("a.example.", dns.TypeA).Pack()
		two := new(dns.Msg).SetQuestion("a.example.", dns.TypeA)
		two.Question = append(two.Question, two.Question[0])
		twice, _ := two.Pack()
		notify, _ := new(dns.Msg).SetNotify("a.example.").Pack()
		response := slices.Clone(good)
		response[2] |= 0x80
		for _, c := range []struct {
			name  string
			wire  []byte
			rcode int // -1: no answer
		}{
			{"nothing", nil, -1}, {"short", good[:11], -1}, {"an answer", response, -1}, {"header only", good[:12], dns.RcodeFormatError},
			{"cut", good[:len(good)-3], dns.RcodeFormatError}, {"no class", good[:len(good)-2], dns.RcodeFormatError}, {"two questions", twice, dns.RcodeFormatError}, {"notify", notify, dns.RcodeNotImplemented},
		} {
			out := b.stub.Handle(t.Context(), c.wire, false)
			if c.rcode < 0 {
				if out != nil {
					t.Errorf("%s got an answer", c.name)
				}
				continue
			}
			m := new(dns.Msg)
			if err := m.Unpack(out); err != nil || m.Rcode != c.rcode || m.Id != binary.BigEndian.Uint16(c.wire) || !m.Response {
				t.Errorf("%s: %v, %v", c.name, m, err)
			}
		}
		if b.count() != 0 {
			t.Fatal("the server was asked")
		}
	})
}

// TestTooMany: the 513th query at the same time is refused and does not wait.
func TestTooMany(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		b.change(func(p *Plan) { p.Mode, p.HoldUntil = Hold, time.Now().Add(HoldMax) })
		var all sync.WaitGroup
		for i := range maxQueries {
			all.Go(func() { b.ask(fmt.Sprintf("n%d.example", i), dns.TypeA) })
		}
		synctest.Wait()
		start := time.Now()
		q, _ := new(dns.Msg).SetQuestion("one-more.example.", dns.TypeA).Pack()
		m := new(dns.Msg)
		if err := m.Unpack(b.stub.Handle(t.Context(), q, true)); err != nil || m.Rcode != dns.RcodeServerFailure || time.Since(start) != 0 {
			t.Fatalf("%v, %v after %v", m, err, time.Since(start))
		}
		all.Wait()
	})
}

// TestForwarder: two resolvers, silence, truncation, and packets of a stranger.
func TestForwarder(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		second, err := b.net.ServeDNS(backup, "*. 60 IN A 192.0.2.88")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = second.Close() }()
		both := b.plan.Links[0]
		both.Resolvers = []netip.AddrPort{router, backup}
		ask := func(l platform.Link) (string, time.Duration) {
			start := time.Now()
			m, err := b.stub.Forwarder().Exchange(t.Context(), l, dns.Question{Name: "a.example.", Qtype: dns.TypeA, Qclass: dns.ClassINET}, false)
			if err != nil {
				return "nobody", time.Since(start)
			}
			return address(m), time.Since(start)
		}
		if a, took := ask(both); a != "192.0.2.77" || took != 0 || len(second.Asked()) != 0 {
			t.Fatalf("%s after %v", a, took)
		}
		b.router.Break(true)
		if a, took := ask(both); a != "192.0.2.88" || took != 0 {
			t.Fatalf("a broken resolver: %s after %v", a, took)
		}
		b.router.Break(false)
		b.net.Set(router.Addr(), fake.Drop)
		if a, took := ask(both); a != "192.0.2.88" || took != secondResolver {
			t.Fatalf("a silent resolver: %s after %v", a, took)
		}
		if a, took := ask(platform.Link{Resolvers: both.Resolvers[:1]}); a != "nobody" || took != forwardTimeout {
			t.Fatalf("nobody else: %s after %v", a, took)
		}
		if a, took := ask(both); a != "192.0.2.88" || took != 0 {
			t.Fatalf("a silent resolver was asked again at once: %s after %v", a, took)
		}
		b.net.Set(router.Addr(), fake.Up)
		time.Sleep(silentRest)
		if a, _ := ask(both); a != "192.0.2.77" {
			t.Fatalf("it never came back: %s", a)
		}
		b.router.TCPOnly(true)
		if a, _ := ask(both); a != "192.0.2.77" || b.net.Dials(router) == 0 {
			t.Fatalf("over TCP: %s", a)
		}
		if a, _ := ask(platform.Link{}); a != "nobody" {
			t.Fatalf("without a resolver: %s", a)
		}
	})
}

// TestForgedAnswers: a packet with another ID, another question or no question is passed
// over; a resolver that changes upper and lower case is believed when nobody better
// answers.
func TestForgedAnswers(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		at := netip.MustParseAddrPort("192.0.2.9:53")
		pc, err := b.net.ListenPacket(at)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = pc.Close() }()
		honest := true
		go func() {
			buf := make([]byte, 1500)
			for {
				n, from, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				q := new(dns.Msg)
				if q.Unpack(buf[:n]) != nil {
					continue
				}
				send := func(addr string, f func(*dns.Msg)) {
					m, _ := records("*. 60 IN A " + addr)(q.Copy())
					m.AuthenticatedData = true
					f(m)
					out, _ := m.Pack()
					_, _ = pc.WriteTo(out, from)
				}
				send("203.0.113.66", func(m *dns.Msg) { m.Id++ })
				send("203.0.113.66", func(m *dns.Msg) { m.Question[0].Name = "other.example." })
				send("203.0.113.66", func(m *dns.Msg) { m.Question = nil })
				send("203.0.113.66", func(m *dns.Msg) { m.Question[0].Qtype = dns.TypeAAAA })
				_, _ = pc.WriteTo([]byte("garbage"), from)
				send("192.0.2.88", func(m *dns.Msg) { m.Question[0].Name = strings.ToLower(m.Question[0].Name) })
				if honest {
					send("192.0.2.77", func(*dns.Msg) {})
				}
			}
		}()
		b.change(func(p *Plan) {
			p.Mode, p.Links = ToNetwork, []platform.Link{{Index: 1, Default: true, Resolvers: []netip.AddrPort{at}}}
		})
		// The name is long, so that its random case is never the lower one by chance.
		m := b.ask(strings.Repeat("abcdefghij", 6)+".example", dns.TypeA, func(m *dns.Msg) { m.SetEdns0(1232, true) })
		if address(m) != "192.0.2.77" || m.AuthenticatedData {
			t.Fatalf("answer = %v", m)
		}
		honest = false
		if got := address(b.ask(strings.Repeat("abcdefghij", 6)+".example.org", dns.TypeA)); got != "192.0.2.88" {
			t.Fatalf("answer = %s", got)
		}
	})
}

// TestIPv6Only: the server does not know the NAT64 prefix of the network, so the stub
// makes the addresses.
func TestIPv6Only(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		b.server = records("old.example. 60 IN A 198.51.100.7", "new.example. 60 IN AAAA 2001:db8::7", "new.example. 60 IN A 198.51.100.8", "ads.example. 60 IN A 0.0.0.0")
		b.change(func(p *Plan) { p.NAT64 = netip.MustParsePrefix("64:ff9b::/96") })
		for name, want := range map[string]string{"old.example": "64:ff9b::c633:6407", "new.example": "2001:db8::7", "ads.example": "NOERROR", "none.example": "NOERROR"} {
			if got := address(b.ask(name, dns.TypeAAAA)); got != want {
				t.Errorf("%s = %s, want %s", name, got, want)
			}
		}
		if got := address(b.ask("old.example", dns.TypeA)); got != "198.51.100.7" {
			t.Errorf("A = %s", got)
		}
		// A program that checks signatures would refuse an address that nobody signed.
		if got := address(b.ask("old.example", dns.TypeAAAA, func(m *dns.Msg) { m.SetEdns0(1232, true) })); got != "NOERROR" {
			t.Errorf("with DO: %s", got)
		}
	})
}

// TestProbeAndTrace: a steering probe arrives and counts as no use of the machine; a trace
// shows where a name went.
func TestProbeAndTrace(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		arrived, forget := b.stub.Expect("0123." + ProbeZone)
		b.ask("4567."+ProbeZone, dns.TypeA)
		select {
		case <-arrived:
			t.Fatal("another name counted")
		default:
		}
		b.ask("0123."+strings.ToUpper(ProbeZone), dns.TypeAAAA)
		<-arrived
		forget()
		if !b.stub.LastQuery().IsZero() || b.count() != 0 || len(b.router.Asked()) != 0 {
			t.Fatal("a probe went on or counted as a query")
		}
		ctx, cancel := context.WithCancel(t.Context())
		lines := b.stub.Trace(ctx)
		b.ask("a.example", dns.TypeA)
		b.ask("nas.lan", dns.TypeA)
		b.ask("wpad.lan", dns.TypeA)
		cancel()
		var got []string
		for l := range lines {
			got = append(got, l.Name+" "+l.Type+" "+l.Way+" "+l.Answer)
		}
		if want := []string{"a.example. A server NOERROR", "nas.lan. A network (eth0) NOERROR", "wpad.lan. A server NOERROR"}; !slices.Equal(got, want) {
			t.Fatalf("lines = %q", got)
		}
		b.ask("a.example", dns.TypeA) // nobody listens any more
		if b.stub.LastQuery().IsZero() {
			t.Fatal("no query counted")
		}
	})
}

// TestServe: both sockets answer, several questions of one connection at the same time.
func TestServe(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		pc, err := b.net.ListenPacket(atStub)
		if err != nil {
			t.Fatal(err)
		}
		l, err := b.net.Listen(atStub)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() { ended <- b.stub.Serve(ctx, pc, l) }()
		quick := records("*. 60 IN A 198.51.100.1")
		b.server = func(q *dns.Msg) (*dns.Msg, error) {
			if strings.HasPrefix(q.Question[0].Name, "slow") {
				time.Sleep(2 * time.Second)
			}
			return quick(q)
		}
		udp, err := b.net.Dial(ctx, "udp", me, atStub)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = udp.Close() }()
		wire, _ := new(dns.Msg).SetQuestion("a.example.", dns.TypeA).Pack()
		if _, err := udp.Write([]byte("garbage")); err != nil {
			t.Fatal(err)
		}
		if _, err := udp.Write(wire); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 1500)
		n, err := udp.Read(buf)
		if m := new(dns.Msg); err != nil || m.Unpack(buf[:n]) != nil || address(m) != "198.51.100.1" {
			t.Fatalf("over UDP: %v, %v", m, err)
		}
		tcp, err := b.net.Dial(ctx, "tcp", me, atStub)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		for _, name := range []string{"slow.example.", "quick.example."} {
			q, _ := new(dns.Msg).SetQuestion(name, dns.TypeA).Pack()
			if err := writeFramed(tcp, q); err != nil {
				t.Fatal(err)
			}
		}
		for _, want := range []struct {
			name string
			took time.Duration
		}{{"quick.example.", 0}, {"slow.example.", 2 * time.Second}} {
			raw, err := readFramed(tcp)
			if m := new(dns.Msg); err != nil || m.Unpack(raw) != nil || m.Question[0].Name != want.name || time.Since(start) != want.took {
				t.Fatalf("over TCP: %v after %v, %v", m, time.Since(start), err)
			}
		}
		if _, err := readFramed(tcp); err == nil || time.Since(start) < tcpIdle {
			t.Fatalf("an idle connection ended after %v with %v", time.Since(start), err)
		}
		cancel()
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	})
}

// FuzzHandle sends anything to the stub: no crash, and every answer is a DNS message with
// the ID of the query.
func FuzzHandle(f *testing.F) {
	for _, name := range []string{"a.example.", "wpad.lan.", "0123." + ProbeZone + ".", "."} {
		m := new(dns.Msg).SetQuestion(name, dns.TypeAAAA)
		m.SetEdns0(1232, true)
		wire, err := m.Pack()
		if err != nil {
			f.Fatal(err)
		}
		f.Add(wire, true)
		f.Add(wire[:len(wire)-3], false)
	}
	f.Add([]byte{0, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0xc0, 12, 0, 1, 0, 1}, false) // a name that points at itself
	answer := records("*. 60 IN A 198.51.100.1")
	plan := &Plan{Mode: ToServer, NAT64: netip.MustParsePrefix("64:ff9b::/96"), Internal: []string{"corp.example"}}
	s := New(Options{
		Plan: func() *Plan { return plan },
		Server: func(_ context.Context, wire []byte) (*dns.Msg, error) {
			q := new(dns.Msg)
			if err := q.Unpack(wire); err != nil {
				return nil, err
			}
			return answer(q)
		},
		Dial: func(context.Context, int, string, netip.AddrPort) (net.Conn, error) {
			return nil, errors.New("no network")
		},
	})
	f.Fuzz(func(t *testing.T, wire []byte, tcp bool) {
		out := s.Handle(t.Context(), wire, tcp)
		if out == nil {
			return
		}
		m := new(dns.Msg)
		if err := m.Unpack(out); err != nil {
			t.Fatalf("the answer is no message: %v", err)
		}
		if !m.Response || m.Id != binary.BigEndian.Uint16(wire) {
			t.Fatalf("answer = %v", m)
		}
		if !tcp && len(out) > 4096 {
			t.Fatalf("%d bytes over UDP", len(out))
		}
	})
}

// TestLateAnswer: an answer that was on its way when the caches were emptied belongs to the
// network or the settings before. It is not kept, and nobody who asks afterwards gets it.
func TestLateAnswer(t *testing.T) {
	t.Run("server", func(t *testing.T) {
		inBench(t, func(t *testing.T, b *bench) {
			before, after := records("*. 60 IN A 198.51.100.1"), records("*. 60 IN A 198.51.100.2")
			b.server = func(q *dns.Msg) (*dns.Msg, error) { time.Sleep(time.Second); return before(q) }
			var first sync.WaitGroup
			first.Go(func() { b.expect("a.example", "198.51.100.1") })
			synctest.Wait()
			b.stub.FlushServer()
			b.mu.Lock()
			b.server = after
			b.mu.Unlock()
			b.expect("a.example", "198.51.100.2")
			first.Wait()
			b.expect("a.example", "198.51.100.2")
			if b.count() != 2 {
				t.Fatalf("asked %d times", b.count())
			}
		})
	})
	t.Run("network", func(t *testing.T) {
		inBench(t, func(_ *testing.T, b *bench) {
			b.change(func(p *Plan) { p.Mode = ToNetwork })
			b.net.Delay(router.Addr(), 100*time.Millisecond)
			var first sync.WaitGroup
			first.Go(func() { b.expect("a.example", "192.0.2.77") })
			time.Sleep(150 * time.Millisecond) // the resolver has answered; the answer is on its way
			if err := b.router.Set("*. 60 IN A 192.0.2.78"); err != nil {
				b.t.Fatal(err)
			}
			b.net.Delay(router.Addr(), 0)
			b.stub.FlushNetwork() // another network, whose link has the same number
			b.expect("a.example", "192.0.2.78")
			first.Wait()
			b.expect("a.example", "192.0.2.78")
		})
	})
}

// TestQueryLimit: no query lasts longer than 4 seconds, whatever comes together: a network
// that changes all the time, a server that is lost late, resolvers that say nothing, and
// the second question of a NAT64 network.
func TestQueryLimit(t *testing.T) {
	limited := func(b *bench, most time.Duration, qtype uint16) *dns.Msg {
		b.t.Helper()
		start := time.Now()
		m := b.ask("a.example", qtype)
		if took := time.Since(start); took > most {
			b.t.Errorf("it took %v", took)
		}
		return m
	}
	t.Run("changes", func(t *testing.T) {
		inBench(t, func(_ *testing.T, b *bench) {
			stop := make(chan struct{})
			go func() {
				for {
					b.change(func(p *Plan) { p.Mode, p.HoldUntil = Hold, time.Now().Add(HoldMax) })
					select {
					case <-stop:
						return
					case <-time.After(time.Second):
					}
				}
			}()
			synctest.Wait()
			if got := address(limited(b, HoldMax, dns.TypeA)); got != "192.0.2.77" {
				b.t.Errorf("answer = %s", got)
			}
			close(stop)
		})
	})
	t.Run("lost late", func(t *testing.T) {
		inBench(t, func(_ *testing.T, b *bench) {
			b.net.Set(router.Addr(), fake.Drop)
			b.server = func(*dns.Msg) (*dns.Msg, error) {
				time.Sleep(3500 * time.Millisecond)
				b.change(func(p *Plan) { p.Mode = ToNetwork })
				return nil, ErrDown
			}
			if got := address(limited(b, 4*time.Second, dns.TypeA)); got != "SERVFAIL" {
				b.t.Errorf("answer = %s", got)
			}
		})
	})
	t.Run("NAT64", func(t *testing.T) {
		inBench(t, func(_ *testing.T, b *bench) {
			b.change(func(p *Plan) { p.NAT64 = netip.MustParsePrefix("64:ff9b::/96") })
			slow := records("*. 60 IN A 198.51.100.1")
			b.server = func(q *dns.Msg) (*dns.Msg, error) { time.Sleep(3 * time.Second); return slow(q) }
			if m := limited(b, 4*time.Second, dns.TypeAAAA); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 0 {
				b.t.Errorf("answer = %v", m)
			}
		})
	})
}

// broken is a socket that opens and then only fails.
type broken struct {
	net.PacketConn
	net.Listener
	tries atomic.Int32
}

var errBroken = errors.New("too many open files")

func (b *broken) ReadFrom([]byte) (int, net.Addr, error) { b.tries.Add(1); return 0, nil, errBroken }
func (b *broken) Accept() (net.Conn, error)              { b.tries.Add(1); return nil, errBroken }
func (*broken) Close() error                             { return nil }

// TestBrokenSocket: a socket that fails again and again is given up after a while and not
// after a moment: the reason may pass, and whoever opens another one must not do so
// thousands of times a second.
func TestBrokenSocket(t *testing.T) {
	inBench(t, func(t *testing.T, b *bench) {
		s, start := new(broken), time.Now()
		if err := b.stub.Serve(t.Context(), s, s); !errors.Is(err, errBroken) {
			t.Fatalf("err = %v", err)
		}
		if took := time.Since(start); took < time.Second || took > time.Minute {
			t.Fatalf("given up after %v and %d tries", took, s.tries.Load())
		}
	})
}
